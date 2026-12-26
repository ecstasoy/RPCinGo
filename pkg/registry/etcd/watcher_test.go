package etcd

import (
	"testing"

	"RPCinGo/pkg/registry"
	"go.etcd.io/etcd/api/v3/mvccpb"
	clientv3 "go.etcd.io/etcd/client/v3"
)

func TestNextDrainsWatchBatch(t *testing.T) {
	kv := func(id string) *mvccpb.KeyValue {
		return &mvccpb.KeyValue{Value: []byte(`{"ID":"` + id + `"}`), CreateRevision: 1, ModRevision: 1}
	}
	ch := make(chan clientv3.WatchResponse, 1)
	ch <- clientv3.WatchResponse{Events: []*clientv3.Event{
		{Type: clientv3.EventTypePut, Kv: kv("A")},
		{Type: clientv3.EventTypePut, Kv: kv("AA")},
		{Type: clientv3.EventTypeDelete, PrevKv: kv("A")},
	}}
	close(ch)
	w := &etcdWatcher{watchCh: ch}
	for i, want := range []string{"A", "AA", "A"} {
		e, err := w.Next()
		if err != nil || e.Instance.ID != want || (i == 2) != (e.Type == registry.EventTypeDelete) {
			t.Fatalf("event %d: %+v %v", i, e, err)
		}
	}
	if _, err := w.Next(); err == nil {
		t.Fatal("expected closed channel")
	}
}
