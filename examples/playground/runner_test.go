package main

import (
	"slices"
	"testing"

	"RPCinGo/pkg/loadbalancer"
	"RPCinGo/pkg/registry"
)

func TestRecordingBalancerPreservesOrder(t *testing.T) {
	// A rejoined B can be appended after C. Only the display should be sorted.
	instances := []*registry.ServiceInstance{
		registry.NewServiceInstance(service, "127.0.0.1", 18081),
		registry.NewServiceInstance(service, "127.0.0.1", 18083),
		registry.NewServiceInstance(service, "127.0.0.1", 18082),
	}
	picker := recordingBalancer{LoadBalancer: loadbalancer.NewRoundRobin()}
	for _, want := range []string{"C", "B", "A"} {
		got, err := picker.Pick(t.Context(), instances)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(picker.candidates, initialNodes) || picker.selected != want || got.Endpoint() != nodes[want] {
			t.Fatalf("want %s, got %s, recorded %+v", want, got.Endpoint(), picker)
		}
	}
}
