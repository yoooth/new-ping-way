// Package topology monitors independent source-bound paths and physical links.
package topology

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
)

type Check struct {
	ID              string `json:"id"`
	Label           string `json:"label"`
	Kind            string `json:"kind"`
	SourceIP        string `json:"sourceIP,omitempty"`
	Target          string `json:"target,omitempty"`
	ExpectedGateway string `json:"expectedGateway,omitempty"`
	SwitchID        string `json:"switchId,omitempty"`
	IfIndex         int    `json:"ifIndex,omitempty"`
	CommunityEnv    string `json:"communityEnv,omitempty"`
	Enabled         bool   `json:"enabled"`
	MaxAgeMs        int64  `json:"maxAgeMs"`
}
type Node struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Checks   []string `json:"checks"`
	Requires []string `json:"requires,omitempty"`
	Rule     string   `json:"rule,omitempty"`
}
type Path struct {
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	VLAN      int      `json:"vlan"`
	SourceIP  string   `json:"sourceIP"`
	Subnet    string   `json:"subnet,omitempty"`
	Gateway   string   `json:"gateway"`
	Confirmed bool     `json:"confirmed"`
	Stages    []string `json:"stages"`
	Via       []string `json:"via,omitempty"`
	Group     string   `json:"group,omitempty"`
}
type Physical struct {
	Chain    []string `json:"chain"`
	Branches []Branch `json:"branches,omitempty"`
}
type Branch struct {
	From string `json:"from"`
	To   string `json:"to"`
}
type Config struct {
	Checks     []Check   `json:"checks"`
	Nodes      []Node    `json:"nodes"`
	Paths      []Path    `json:"paths"`
	Physical   *Physical `json:"physical,omitempty"`
	IntervalMs int64     `json:"intervalMs,omitempty"`
}

func ipv4(s string) bool { return net.ParseIP(s).To4() != nil }

func Load(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	var cfg Config
	d := json.NewDecoder(io.LimitReader(f, 1<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(&cfg); err != nil {
		return cfg, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return cfg, fmt.Errorf("unexpected extra JSON data")
	}
	return cfg, cfg.validate()
}

func (c *Config) validate() error {
	if c.IntervalMs == 0 {
		c.IntervalMs = 5000
	}
	if c.IntervalMs < 2000 || c.IntervalMs > 3600000 {
		return fmt.Errorf("intervalMs must be 2000–3600000")
	}
	if len(c.Checks) == 0 || len(c.Checks) > 256 || len(c.Nodes) > 256 || len(c.Paths) > 64 {
		return fmt.Errorf("invalid topology size")
	}
	checks := map[string]Check{}
	for _, ch := range c.Checks {
		if ch.ID == "" || checks[ch.ID].ID != "" || ch.MaxAgeMs < c.IntervalMs+7000 {
			return fmt.Errorf("invalid ID or maxAgeMs: %s", ch.ID)
		}
		switch ch.Kind {
		case "local":
		case "icmp", "snmp-port":
			if ch.Enabled && (!ipv4(ch.SourceIP) || !ipv4(ch.Target) || (ch.ExpectedGateway != "" && !ipv4(ch.ExpectedGateway))) {
				return fmt.Errorf("invalid IPv4 route: %s", ch.ID)
			}
			if ch.Enabled && ch.Kind == "snmp-port" && (ch.SwitchID == "" || ch.IfIndex <= 0 || ch.IfIndex > 2147483647 || ch.CommunityEnv == "") {
				return fmt.Errorf("SNMP check %s needs switchId, ifIndex, communityEnv", ch.ID)
			}
		default:
			return fmt.Errorf("unknown check kind: %s", ch.Kind)
		}
		checks[ch.ID] = ch
	}
	nodes := map[string]Node{}
	for _, n := range c.Nodes {
		if n.ID == "" || nodes[n.ID].ID != "" || len(n.Checks) == 0 || (n.Rule != "" && n.Rule != "all" && n.Rule != "any") {
			return fmt.Errorf("invalid node: %s", n.ID)
		}
		for _, id := range n.Checks {
			if checks[id].ID == "" {
				return fmt.Errorf("unknown check %s", id)
			}
		}
		nodes[n.ID] = n
	}
	visited := map[string]int{}
	var walk func(string) error
	walk = func(id string) error {
		if nodes[id].ID == "" {
			return fmt.Errorf("unknown dependency %s", id)
		}
		if visited[id] == 1 {
			return fmt.Errorf("dependency cycle %s", id)
		}
		if visited[id] == 2 {
			return nil
		}
		visited[id] = 1
		for _, dep := range nodes[id].Requires {
			if err := walk(dep); err != nil {
				return err
			}
		}
		visited[id] = 2
		return nil
	}
	for id := range nodes {
		if err := walk(id); err != nil {
			return err
		}
	}
	paths := map[string]bool{}
	for _, p := range c.Paths {
		if p.ID == "" || paths[p.ID] || len(p.Stages) == 0 || !ipv4(p.SourceIP) || p.VLAN < 1 || p.VLAN > 4094 {
			return fmt.Errorf("invalid path: %s", p.ID)
		}
		if p.Subnet != "" {
			_, subnet, err := net.ParseCIDR(p.Subnet)
			if err != nil || !subnet.Contains(net.ParseIP(p.SourceIP)) {
				return fmt.Errorf("source not in path subnet: %s", p.ID)
			}
		}
		if p.Confirmed && !ipv4(p.Gateway) {
			return fmt.Errorf("confirmed path needs gateway: %s", p.ID)
		}
		for _, id := range p.Stages {
			if nodes[id].ID == "" {
				return fmt.Errorf("unknown path stage %s", id)
			}
			for _, cid := range nodes[id].Checks {
				ch := checks[cid]
				if p.Confirmed && ch.Kind == "icmp" && ch.Enabled && (ch.SourceIP != p.SourceIP || (ch.Target != p.Gateway && ch.ExpectedGateway != p.Gateway)) {
					return fmt.Errorf("path %s has mismatched source or gateway in %s", p.ID, cid)
				}
			}
		}
		paths[p.ID] = true
	}
	if c.Physical != nil {
		for _, id := range c.Physical.Chain {
			if nodes[id].ID == "" {
				return fmt.Errorf("unknown physical node %s", id)
			}
		}
		for _, b := range c.Physical.Branches {
			if nodes[b.From].ID == "" || nodes[b.To].ID == "" {
				return fmt.Errorf("unknown physical branch")
			}
		}
	}
	return nil
}
