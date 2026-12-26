//go:build integration

package main

import (
	"os"
	"testing"
)

func TestLargeCapture(t *testing.T) {
	if os.Getenv("PLAYGROUND_LARGE") != "1" {
		t.Skip("set PLAYGROUND_LARGE=1 for 100 real RPC nodes")
	}
	old := *capturePath
	*capturePath = "probe"
	defer func() { *capturePath = old }()
	setNodePorts(firstPort + maxNodes)
	defer setNodePorts(firstPort)
	for _, name := range []string{"failover", "weighted", "hash", "breaker"} {
		t.Run(name, func(t *testing.T) {
			x, err := captureScenario(t.Context(), name, 100)
			if err != nil {
				t.Fatal(err)
			}
			if err := validatePolicy(x, nodeIDs[:100]); err != nil {
				t.Fatal(err)
			}
			t.Logf("captured %d calls", len(x.Frames))
		})
	}
}
