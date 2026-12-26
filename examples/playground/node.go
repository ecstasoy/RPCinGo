package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"strconv"
	"time"

	"RPCinGo/pkg/protocol"
	"RPCinGo/pkg/registry/etcd"
	"RPCinGo/pkg/server"
)

func startNode(ctx context.Context, name string, run int64, ports portRange) (*exec.Cmd, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, exe, "-node", name, "-run", strconv.FormatInt(run, 10))
	if ports != 0 {
		cmd.Args = append(cmd.Args, "-node-base", strconv.Itoa(int(ports)))
	}
	if *capturePath != "" {
		cmd.Args = append(cmd.Args, "-capture", *capturePath)
	}
	cmd.Env = append(os.Environ(), "GOMAXPROCS=2")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	// EOF also reaches the child if the parent dies without sending a signal.
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	cmd.Cancel = pipe.Close
	cmd.WaitDelay = 4 * time.Second // Bound shutdown if etcd is unavailable.
	if err := cmd.Start(); err != nil {
		pipe.Close()
		return nil, err
	}
	return cmd, nil
}

type child struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func (c *cluster) start(name string) error {
	if c.children == nil {
		c.children = make(map[string]*child)
	}

	cmd, err := startNode(c.ctx, name, c.run, c.ports)
	if err != nil {
		return fmt.Errorf("start node %s (%s): %w", name, c.ports.address(name), err)
	}
	log.Printf("node %s (%s) pid=%d", name, c.ports.address(name), cmd.Process.Pid)
	done := make(chan struct{})
	c.children[name] = &child{cmd, done}
	c.wg.Go(func() {
		defer close(done)
		err := cmd.Wait()
		if c.ctx.Err() != nil {
			return
		}
		if c.ready.Load() {
			log.Printf("node %s exited (pid=%d): %v", name, cmd.Process.Pid, err)
			return
		}
		c.cancel(fmt.Errorf("node %s (%s) exited unexpectedly: %v", name, c.ports.address(name), err))
	})
	return nil
}

type pingRequest struct {
	Message string `json:"message"`
	Fail    bool   `json:"fail"`
	Target  string `json:"target,omitempty"`
	DelayMS int    `json:"delayMs,omitempty"`
}
type pingReply struct {
	Node string `json:"node"`
	Echo string `json:"echo"`
}

func handlePing(name string, req *protocol.Request) (any, error) {
	data, ok := req.Args.([]byte)
	var ping pingRequest
	if !ok || json.Unmarshal(data, &ping) != nil || ping.DelayMS < 0 || ping.DelayMS > 650 {
		return nil, server.ErrInvalidArgument
	}
	if ping.Target == "" || ping.Target == name {
		if ping.Fail {
			return nil, fmt.Errorf("injected error from node %s", name)
		}
		time.Sleep(time.Duration(ping.DelayMS) * time.Millisecond)
	}
	return pingReply{name, ping.Message}, nil
}

func serveNode(ctx context.Context, name string, cfg *etcd.Config) error {
	addr, ok := nodes[name]
	if !ok {
		return fmt.Errorf("unknown node %q", name)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		io.Copy(io.Discard, os.Stdin)
		cancel()
	}()

	reg, err := etcd.NewEtcdRegistry(cfg)
	if err != nil {
		return err
	}
	defer reg.Close()
	opts := []server.Option{server.WithAddress(addr), server.WithRegistry(service, "v1", reg)}
	if *capturePath != "" {
		// A 100-node rotation at 20/s plus a 5s cooldown reaches the default
		// 10s idle read deadline. Hash traffic can leave sockets idle longer.
		// Keep them open throughout the take without extending the RPC timeout.
		opts = append(opts, server.WithTimeout(captureTimeout, 10*time.Second))
	}
	srv := server.NewServer(opts...)
	if err := srv.RegisterMethod(service, "Ping", func(_ context.Context, req *protocol.Request) (any, error) {
		return handlePing(name, req)
	}); err != nil {
		return err
	}
	err = srv.Start(ctx)
	if ctx.Err() == nil {
		return err
	}
	// Serve closes the listener on cancellation. Stop also deregisters the node.
	if err := srv.Stop(); err != nil && !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}
