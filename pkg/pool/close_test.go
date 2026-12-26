package pool

import (
	"net"
	"sync"
	"testing"
)

// Releasing the last in-flight call can overlap a discovery Watch removal.
func TestReleaseDuringClose(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	for range 32 {
		p, err := NewConnectionPool(listener.Addr().String(), WithPoolSize(1, 0))
		if err != nil {
			t.Fatal(err)
		}
		conn, err := p.Get()
		if err != nil {
			p.Close()
			t.Fatal(err)
		}
		peer, err := listener.Accept()
		if err != nil {
			conn.Close()
			p.Close()
			t.Fatal(err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() { <-start; conn.Release() })
		wg.Go(func() { <-start; p.Close() })
		wg.Go(func() { <-start; p.cleanup() })
		wg.Go(func() { <-start; p.healthCheck() })
		close(start)
		wg.Wait()
		if conn.IsHealthy() || p.Stats().IdleSize != 0 {
			peer.Close()
			t.Fatal("closed pool retained a connection")
		}
		peer.Close()
	}
}
