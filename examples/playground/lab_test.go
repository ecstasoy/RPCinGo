package main

import (
	"RPCinGo/pkg/protocol"
	"RPCinGo/pkg/registry"
	"encoding/json"
	"strings"
	"testing"
)

func TestSources(t *testing.T) {
	for id, s := range loadSources() {
		if s.Line == 0 || !strings.HasPrefix(s.Code, "func ") || !strings.Contains(s.Code, s.Func+"(") {
			t.Errorf("missing %s: %s", id, s.Path)
		}
	}
}
func TestSettings(t *testing.T) {
	d := testDemo(t)
	h := d.handler()
	for _, bad := range []string{`{}`, `{"rate":-1}`, `{"target":"F"}`, `{"bogus":true}`} {
		post(t, h, "/api/settings", bad, 400)
	}
	post(t, h, "/api/scale", `{"count":101}`, 400)
	post(t, h, "/api/scale", `{"count":4}`, 409)
	post(t, h, "/api/once", `{"send":true}`, 409)
	var list []*registry.ServiceInstance
	for i := range 3 {
		list = append(list, registry.NewServiceInstance(service, "127.0.0.1", 18081+i))
	}
	o := defaultSettings
	o.Algorithm = "weighted-round-robin"
	raw, _ := json.Marshal(o)
	v := post(t, h, "/api/settings", string(raw), 202)
	if v.Settings != o {
		t.Fatal("settings were not applied")
	}
	for _, node := range "AAABBC" {
		instance, err := d.c.picker.Pick(t.Context(), list)
		if err != nil || portRange(0).nodeName(instance) != string(node) {
			t.Fatalf("expected %c, got %v, %v", node, instance, err)
		}
	}
	if list[0].Weight == 3 {
		t.Fatal("mutated discovery data")
	}
}
func TestTargetedFault(t *testing.T) {
	req := protocol.NewRequest(service, "Ping", []byte(`{"target":"C","fail":true,"message":"hello"}`))
	if got, err := handlePing("A", req); err != nil || got != (pingReply{"A", "hello"}) {
		t.Fatal(got, err)
	}
	if _, err := handlePing("C", req); err == nil {
		t.Fatal("missing error")
	}
}

func TestLargeMembership(t *testing.T) {
	d := testDemo(t)
	d.members = nodeIDs
	if nodeIDs[25] != "Z" || nodeIDs[26] != "AA" || nodeIDs[99] != "CV" || nodes["CV"] != "127.0.0.1:18180" {
		t.Fatal(nodeIDs)
	}
	d.down = "A"
	d.last.registered = nodeIDs[1:]
	d.last.candidates = nodeIDs[1:]
	v := d.snapshot()
	if !v.CanRestart || v.Nodes[0].Candidate || *v.Nodes[0].Registered || !v.Nodes[26].Candidate {
		t.Fatal("A and AA membership not independent")
	}
	d.down = ""
	o := defaultSettings
	o.Algorithm = "weighted-round-robin"
	o.Target = "CV"
	o.Weights = strings.Repeat("1", 99) + "3"
	if err := d.configure(o); err != nil {
		t.Fatal(err)
	}
	instances := []*registry.ServiceInstance{registry.NewServiceInstance(service, "127.0.0.1", 18180), registry.NewServiceInstance(service, "127.0.0.1", 18081)}
	for _, want := range []string{"CV", "CV", "CV", "A"} {
		got, err := d.c.picker.Pick(t.Context(), instances)
		if err != nil || portRange(0).nodeName(got) != want {
			t.Fatalf("expected %s, got %v, %v", want, got, err)
		}
	}
}
