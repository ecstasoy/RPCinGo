// Command playground runs three local RPC servers against a real etcd registry.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"RPCinGo/pkg/client"
	"RPCinGo/pkg/loadbalancer"
	"RPCinGo/pkg/registry/etcd"
)

const service = "Playground"

var capturePath = flag.String("capture", "", "record isolated RPC experiments to a new JSON file")

var allSizes = flag.Bool("all-sizes", false, "capture all four replay sizes (3, 10, 30, 100)")

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	site := flag.String("live-site", "", "serve a local kunhua.sh static export with private Live clusters")
	liveAPI := flag.Bool("live-api", false, "serve the loopback Live API for the kunhua.sh HTTPS proxy")
	nodePort := flag.Int("node-base", 0, "internal sandbox node port range")
	check := flag.Bool("check", false, "exit after verifying 60 round-robin calls")
	node := flag.String("node", "", "internal child process ID")
	run := flag.Int64("run", time.Now().UnixNano(), "registry namespace shared by the child processes")
	input := flag.String("export", "", "export a recording as a static replay site")
	out := flag.String("out", "", "new directory for the static site")
	release := flag.Bool("release", false, "require a clean, published recording revision")
	flag.Parse()
	if *allSizes && *capturePath == "" {
		log.Fatal("-all-sizes requires -capture")
	}
	if *nodePort != 0 {
		if *node == "" || *nodePort < 1024 || *nodePort > 65535-maxNodes {
			log.Fatal("invalid node port range")
		}
		setNodePorts(*nodePort)
	}
	if *site != "" || *liveAPI {
		if (*site != "" && *liveAPI) || *node != "" || *check || *capturePath != "" || *input != "" || *out != "" || *release {
			log.Fatal("use -live-site or -live-api by itself")
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := serveLive(ctx, *site); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *input != "" || *out != "" || *release {
		if *input == "" || *out == "" || *capturePath != "" || *check || *node != "" {
			log.Fatal("use -export recording.json -out new-directory [-release]")
		}
		if err := exportSite(*input, *out, *release); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *capturePath != "" {
		if *check {
			log.Fatal("-capture and -check cannot be combined")
		}
		setNodePorts(firstPort + maxNodes)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *node != "" {
		if err := serveNode(ctx, *node, registryConfig(*run)); err != nil {
			log.Fatalf("node %s (%s): %v", *node, nodes[*node], err)
		}
		return
	}
	if *capturePath != "" {
		if err := capture(ctx, *capturePath); err != nil {
			log.Fatal(err)
		}
		return
	}
	drive := interactive
	if *check {
		drive = nil
	}
	if err := runCluster(ctx, *run, drive); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}

func registryConfig(run int64) *etcd.Config {
	cfg := etcd.DefaultConfig()
	if endpoints := os.Getenv("ETCD_ENDPOINTS"); endpoints != "" {
		cfg.Endpoints = strings.Split(endpoints, ",")
	}
	// A previous crash can leave live leases until their TTL expires.
	cfg.KeyPrefix = fmt.Sprintf("/rpcingo/playground/%d", run)
	if *capturePath != "" {
		cfg.KeyPrefix = fmt.Sprintf("/rpcingo/capture/%d", run)
	}
	cfg.LeaseTTL = 5
	return cfg
}

type cluster struct {
	ports     portRange
	ctx       context.Context
	cancel    context.CancelCauseFunc
	wg        sync.WaitGroup
	run       int64
	discovery *etcd.EtcdDiscovery
	client    *client.Client
	picker    *recordingBalancer
	ready     atomic.Bool
	children  map[string]*child
}

func runCluster(ctx context.Context, run int64, drive func(*cluster) error) error {
	return runClusterOn(ctx, run, 0, drive)
}

func runClusterOn(ctx context.Context, run int64, ports portRange, drive func(*cluster) error) error {
	return runWithNodes(ctx, run, ports, initialNodes, drive)
}

func runWithNodes(ctx context.Context, run int64, ports portRange, members membership, drive func(*cluster) error) error {
	cfg := registryConfig(run)
	discovery, err := etcd.NewEtcdDiscovery(cfg)
	if err != nil {
		return err
	}
	defer discovery.Close()
	log.Printf("etcd %v, prefix %s", cfg.Endpoints, cfg.KeyPrefix)

	group, cancel := context.WithCancelCause(ctx)
	c := &cluster{
		ctx: group, cancel: cancel, run: run, discovery: discovery, ports: ports,
		picker: &recordingBalancer{ports: ports, LoadBalancer: loadbalancer.NewRoundRobin()},
	}
	defer func() {
		cancel(nil)
		c.wg.Wait()
		if c.client != nil {
			c.client.Close()
		}
	}()
	for _, name := range members {
		if err := c.start(name); err != nil {
			return err
		}
	}

	if err := ports.waitForNodes(group, discovery, members); err != nil {
		return err
	}
	c.client, err = client.NewDiscoveryClient(
		client.WithDiscovery(discovery),
		client.WithWatch(true),
		client.WithClientInterceptors(observeRequest),
		client.WithLoadBalancer(c.picker),
		client.WithCircuitBreaker(false),
		client.WithPoolSize(1, 0),
		client.WithTimeout(500*time.Millisecond),
	)
	if err != nil {
		return err
	}
	if err := c.verifyRoundRobin(len(members)); err != nil {
		return err
	}
	if drive != nil {
		c.ready.Store(true)
		return drive(c)
	}
	return nil
}

func (p portRange) waitForNodes(ctx context.Context, discovery *etcd.EtcdDiscovery, members membership) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		instances, err := discovery.GetInstances(ctx, service)
		if err != nil {
			if ctx.Err() != nil {
				err = context.Cause(ctx)
			}
			return fmt.Errorf("discover %s at %v: %w", service, members, err)
		}
		found := p.nodeNames(instances)
		if slices.Equal(found, members) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for registration (want %v, found %q): %w", members, found, context.Cause(ctx))
		case <-ticker.C:
		}
	}
}

func (c *cluster) verifyRoundRobin(size int) error {
	counts := make(map[string]int)
	var order []string
	calls := max(60, 2*size)
	for i := 0; i < calls; i++ {
		result := c.ping(defaultSettings, false)
		if result.err != nil {
			return fmt.Errorf("Ping #%d: %w", i+1, result.err)
		}
		name := result.selected
		if i < size {
			if counts[name] > 0 {
				return fmt.Errorf("Ping #%d: duplicate node %s in first rotation", i+1, name)
			}
			order = append(order, name)
		} else if want := order[i%len(order)]; name != want {
			return fmt.Errorf("Ping #%d: got %s, expected %s", i+1, name, want)
		}
		counts[name]++
	}
	log.Printf("Playground.Ping: %d/%d successful, rotation %v, counts %v", calls, calls, order, counts)
	return nil
}
