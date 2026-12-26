package client

import (
	"context"
	"errors"
	"testing"
	"time"

	"RPCinGo/pkg/protocol"
	"RPCinGo/pkg/server"
)

func TestCanceledRequestReleasesPoolSlot(t *testing.T) {
	srv := server.NewServer(server.WithAddress("127.0.0.1:0"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first, abort := context.WithCancel(ctx)
	defer abort()
	unblock := make(chan struct{})
	if err := srv.RegisterMethod("Test", "Slow", func(context.Context, *protocol.Request) (any, error) {
		abort() // The call owns the only slot and is waiting for its response.
		<-unblock
		return "late", nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.RegisterMethod("Test", "Ping", func(context.Context, *protocol.Request) (any, error) { return "ok", nil }); err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Start(ctx) }()
	defer srv.Stop()
	defer close(unblock)
	addr := waitForAddrClient(t, srv, time.Second)
	c, err := NewClient(addr, WithPoolSize(1, 0), WithTimeout(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.Call(first, "Test", "Slow", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled send, got %v", err)
	}
	if _, err = c.Call(ctx, "Test", "Ping", nil); err != nil {
		t.Fatalf("pool failed to replace closed connection: %v", err)
	}
}
