package main

import (
	"fmt"
	"slices"
	"strings"

	"RPCinGo/pkg/registry"
)

const maxNodes = 100
const firstPort = 18081

// Stable labels and loopback ports survive restarts and resizes.
// A..Z, AA..AZ, BA..BZ, CA..CV.
type membership []string

var nodeIDs = make(membership, maxNodes)
var nodes = make(map[string]string, maxNodes)
var nodeIndex = make(map[string]int, maxNodes)
var initialNodes = nodeIDs[:3]
var basePort = firstPort

func init() {
	for i := range nodeIDs {
		name := string(rune('A' + i%26))
		if i >= 26 {
			name = string(rune('A'+i/26-1)) + name
		}
		nodeIDs[i] = name
		nodeIndex[name] = i
	}
	setNodePorts(firstPort)
}

// Set once at process startup. Capture and Live can run side by side.
func setNodePorts(base int) {
	basePort = base
	for i, name := range nodeIDs {
		nodes[name] = fmt.Sprintf("127.0.0.1:%d", base+i)
	}
}

func nodeName(instance *registry.ServiceInstance) string {
	i := instance.Port - basePort
	if i < 0 || i >= maxNodes || instance.Address != "127.0.0.1" {
		return "?"
	}
	return nodeIDs[i]
}

// Membership comparisons use port order. Never reorder the actual Pick input.
func nodeNames(instances []*registry.ServiceInstance) membership {
	names := make(membership, len(instances))
	for i, inst := range instances {
		names[i] = nodeName(inst)
	}
	slices.SortFunc(names, func(a, b string) int { return nodeIndex[a] - nodeIndex[b] })
	return names
}

func (m membership) String() string {
	if m == nil {
		return "unknown"
	}
	return strings.Join(m, ",")
}
