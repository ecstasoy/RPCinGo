// Kunhua Huang 2026

package etcd

import (
	"RPCinGo/pkg/registry"
	"context"
	"encoding/json"
	"fmt"
	"sync"

	clientv3 "go.etcd.io/etcd/client/v3"
)

type etcdWatcher struct {
	mu      sync.Mutex
	pending []*clientv3.Event
	watchCh clientv3.WatchChan
	stopCh  chan struct{}
	cancel  context.CancelFunc
}

// Next blocks until the next etcd watch event can be translated into a
// registry.Event.
func (ew *etcdWatcher) Next() (*registry.Event, error) {
	// One etcd response can contain many keys. Keep the unconsumed events
	// for later Next calls, including deletes during a bulk scale-in.
	ew.mu.Lock()
	defer ew.mu.Unlock()
	for {
		if len(ew.pending) == 0 {
			select {
			case <-ew.stopCh:
				return nil, fmt.Errorf("watcher stopped")
			case resp, ok := <-ew.watchCh:
				if !ok {
					return nil, fmt.Errorf("watch channel closed")
				}
				if err := resp.Err(); err != nil {
					return nil, err
				}
				ew.pending = resp.Events
				continue
			}
		}
		select {
		case <-ew.stopCh:
			return nil, fmt.Errorf("watcher stopped")
		default:
		}
		ev := ew.pending[0]
		ew.pending = ew.pending[1:]
		var instance registry.ServiceInstance

		if ev.Type == clientv3.EventTypeDelete {
			if ev.PrevKv != nil {
				_ = json.Unmarshal(ev.PrevKv.Value, &instance)
			}
			return &registry.Event{Type: registry.EventTypeDelete, Instance: &instance}, nil
		}

		if err := json.Unmarshal(ev.Kv.Value, &instance); err != nil {
			fmt.Println("warning: unmarshal service instance failed:", err)
			continue
		}

		eventType := registry.EventTypeUpdate
		if ev.IsCreate() {
			eventType = registry.EventTypeAdd
		}

		return &registry.Event{Type: eventType, Instance: &instance}, nil
	}
}

// Stop cancels the underlying etcd watch and unblocks Next.
func (ew *etcdWatcher) Stop() {
	ew.cancel()
	close(ew.stopCh)
}
