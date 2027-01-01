package daemoncmd

import (
	"sort"
	"time"

	"github.com/codebay-labs/codebay-go/internal/protocol"
)

func (m *meshManager) topology() (protocol.MeshTopology, error) {
	out := protocol.MeshTopology{ObservedAt: time.Now().UnixMilli(), Nodes: []protocol.MeshTopologyNode{}}
	// Pair the configuration with its active network without holding the
	// reconfiguration mutex during a database query.
	m.mu.Lock()
	c := m.cfg
	n := m.current.Load()
	relay := m.relay.URL != ""
	m.mu.Unlock()
	if c == nil {
		out.Nodes = append(out.Nodes, protocol.MeshTopologyNode{Local: true})
		return out, nil
	}
	out.Active = n != nil && !c.Detached
	out.Managed = c.Managed
	out.LocalSlot = c.Node
	if c.Roster != nil {
		out.Version = c.Roster.Version
	}
	if out.Active {
		progress, err := n.Store.Progress()
		if err != nil {
			return out, err
		}
		out.Online, out.Copies = n.Health(progress)
	}
	names := map[int]string{}
	for host, slot := range c.Hosts {
		names[slot] = host
	}
	state := func(host string) string { v, _ := m.states.Load(host); s, _ := v.(string); return s }
	for slot, peer := range c.Peers {
		node := protocol.MeshTopologyNode{Host: names[slot], Slot: slot, Local: slot == c.Node, State: state(names[slot]), DirectConfigured: peer.Address != "", RelayConfigured: relay}
		if out.Active {
			if !node.Local {
				node.ObservedRoute = n.AutonomousRoute(slot)
			}
			node.HistorySince, node.HistoryComplete, node.HistoryReady, node.HistoryKnown = n.HistoryCoverage(slot)
		}
		if c.Roster != nil {
			if route, ok := c.Roster.Directory[slot]; ok {
				if route.Tailscale != "" {
					node.PhoneRoutes = append(node.PhoneRoutes, "tailscale")
				}
				if route.Relay != "" {
					node.PhoneRoutes = append(node.PhoneRoutes, "relay")
				}
				if len(route.LAN) > 0 {
					node.PhoneRoutes = append(node.PhoneRoutes, "lan")
				}
			}
		}
		out.Nodes = append(out.Nodes, node)
	}
	for host, retired := range c.Retired {
		out.Nodes = append(out.Nodes, protocol.MeshTopologyNode{Host: host, Slot: retired.Node, Retired: true, State: state(host)})
	}
	sort.Slice(out.Nodes, func(i, j int) bool { return out.Nodes[i].Slot < out.Nodes[j].Slot })
	return out, nil
}
