package application

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestManualInventoryDefaultPorts(t *testing.T) {
	ports, err := NormalizePorts(nil)
	if err != nil || len(ports) != 2029 || !slices.IsSorted(ports) {
		t.Fatalf("unexpected default count %d or order: %v", len(ports), err)
	}
	want := append(DefaultTaskPorts(), 23, 3268, 3269, 5986, 6443, 11211)
	for port := 8000; port <= 10000; port++ {
		want = append(want, port)
	}
	slices.Sort(want)
	if !slices.Equal(ports, slices.Compact(want)) {
		t.Fatal("the default inventory is missing a port or extends beyond its specified ranges")
	}
	limit := make([]int, MaxInventoryPorts)
	for i := range limit {
		limit[i] = i + 1
	}
	if got, err := NormalizePorts(append(slices.Clone(limit), limit[0])); err != nil || !slices.Equal(got, limit) {
		t.Fatalf("duplicate at the inventory limit was not normalized: %v", err)
	}
	if _, err := NormalizePorts(append(limit, MaxInventoryPorts+1)); err == nil {
		t.Fatal("accepted a port outside the TCP port range")
	}
}

func TestProjectScopeCannotExpandOrInjectTargets(t *testing.T) {
	raw, _ := json.Marshal([]string{"10.20.0.0/24"})
	p := Project{CIDRs: raw}
	for _, input := range [][]string{{"10.20.0.1;id"}, {"example.com"}, {"10.20.0.0/16"}, {"10.21.0.1"}, {"0.0.0.0/0"}, {"::ffff:10.20.0.1"}, {"fe80::1%eth0"}} {
		if _, e := ExpandTargets(p, input); e == nil {
			t.Fatalf("scope accepted %v", input)
		}
	}
	ips, e := ExpandTargets(p, []string{"10.20.0.0/30", "10.20.0.1"})
	if e != nil || len(ips) != 4 {
		t.Fatalf("wrong expansion %v %v", ips, e)
	}
	if _, e = NormalizePorts([]int{0, 80}); e == nil {
		t.Fatal("invalid port accepted")
	}
}
