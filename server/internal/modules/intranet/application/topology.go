package application

import (
	"context"
	"fmt"
	"net/netip"
	"time"
)

func (f *Facade) Topology(ctx context.Context, user int, id string) (*TopologyGraph, error) {
	inventory, e := f.Store.Inventory(ctx, user, id, 300, 500)
	if e != nil {
		return nil, e
	}
	p := inventory.Project
	out := &TopologyGraph{Nodes: []GraphNode{}, Edges: []GraphEdge{}, Truncated: inventory.HostCount > 300 || inventory.ServiceCount > 500, ObservedAt: time.Now().UTC(), InventorySource: inventory.Source}
	org := fmt.Sprintf("org:%d", p.OrganizationID)
	root := "project:" + p.ID
	out.Nodes = append(out.Nodes, GraphNode{ID: org, Label: p.OrganizationName, Kind: "organization"}, GraphNode{ID: root, Label: p.DisplayName, Kind: "project"})
	edge := func(a, b, label, kind string) {
		out.Edges = append(out.Edges, GraphEdge{ID: a + ">" + b, Source: a, Target: b, Label: label, Kind: kind})
	}
	edge(org, root, "归属", "membership")
	for _, cidr := range p.Networks() {
		key := "range:" + cidr
		out.Nodes = append(out.Nodes, GraphNode{ID: key, Label: cidr, Kind: "range"})
		edge(root, key, "授权范围", "scope")
	}
	included := map[string]bool{}
	for _, h := range inventory.Hosts {
		key := "host:" + h.IP
		included[h.IP] = true
		out.Nodes = append(out.Nodes, GraphNode{ID: key, Label: h.IP, Kind: "host", Details: map[string]any{"hostname": h.Hostname, "operatingSystem": h.OperatingSystem, "assetId": fmt.Sprint(h.AssetID), "lastSeenAt": h.LastSeenAt}})
		ip, _ := netip.ParseAddr(h.IP)
		for _, cidr := range p.Networks() {
			prefix, _ := netip.ParsePrefix(cidr)
			if prefix.Contains(ip) {
				edge("range:"+cidr, key, "地址归属", "membership")
				break
			}
		}
	}
	for _, service := range inventory.Services {
		if !included[service.IP] {
			out.Truncated = true
			continue
		}
		key := "service:" + service.ID
		out.Nodes = append(out.Nodes, GraphNode{ID: key, Label: fmt.Sprintf("%d/%s %s", service.Port, service.Protocol, service.ServiceName), Kind: "service", Details: map[string]any{"ip": service.IP, "port": service.Port, "version": service.Version, "banner": service.Banner, "observationId": service.ObservationID}})
		edge("host:"+service.IP, key, "已观测服务", "observed")
	}
	return out, nil
}
