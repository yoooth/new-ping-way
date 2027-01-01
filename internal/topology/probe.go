package topology

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"time"
)

type Observation struct {
	State      string   `json:"state"`
	ObservedAt int64    `json:"observedAt"`
	Evidence   string   `json:"evidence"`
	RTTMs      *float64 `json:"rttMs,omitempty"`
}
type route struct {
	Gateway string `json:"gateway"`
	Dev     string `json:"dev"`
	Type    string `json:"type"`
}

func parseRoute(out []byte, expected string) (route, error) {
	var routes []route
	if json.Unmarshal(out, &routes) != nil || len(routes) != 1 || routes[0].Dev == "" {
		return route{}, fmt.Errorf("route lookup returned no usable route")
	}
	r := routes[0]
	if r.Gateway != expected {
		return r, fmt.Errorf("route mismatch: expected %s, found %s", gatewayLabel(expected), gatewayLabel(r.Gateway))
	}
	if r.Type != "" && r.Type != "unicast" && r.Type != "local" {
		return r, fmt.Errorf("unusable route type: %s", r.Type)
	}
	return r, nil
}
func verifyRoute(ctx context.Context, ch Check) (route, error) {
	out, err := exec.CommandContext(ctx, "ip", "-j", "-4", "route", "get", ch.Target, "from", ch.SourceIP).Output()
	if err != nil {
		return route{}, fmt.Errorf("route lookup failed (iproute2 or source routing unavailable)")
	}
	return parseRoute(out, ch.ExpectedGateway)
}
func gatewayLabel(g string) string {
	if g == "" {
		return "on-link"
	}
	return g
}

var rttRE = regexp.MustCompile(`time[=<]([0-9.]+)`)

func probe(parent context.Context, ch Check) (obs Observation) {
	defer func() { obs.ObservedAt = time.Now().UnixMilli() }()
	obs.State = "unknown"
	if !ch.Enabled {
		obs.Evidence = "Not configured"
		return
	}
	if ch.Kind == "local" {
		obs.State = "up"
		obs.Evidence = "Monitor running"
		return
	}
	if runtime.GOOS != "linux" {
		obs.Evidence = "Source-bound probes require Linux"
		return
	}
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	first, err := verifyRoute(ctx, ch)
	if err != nil {
		obs.Evidence = err.Error()
		return
	}
	if ch.Kind == "icmp" {
		cmd := exec.CommandContext(ctx, "ping", "-n", "-4", "-c", "1", "-W", "2", "-I", ch.SourceIP, ch.Target)
		cmd.Env = append(os.Environ(), "LC_ALL=C")
		out, err := cmd.CombinedOutput()
		if err == nil {
			obs.State, obs.Evidence = "up", "ICMP reply"
			if match := rttRE.FindSubmatch(out); len(match) == 2 {
				if v, e := strconv.ParseFloat(string(match[1]), 64); e == nil {
					obs.RTTMs = &v
				}
			}
		} else {
			var exit *exec.ExitError
			if ctx.Err() == nil && errors.As(err, &exit) && exit.ExitCode() == 1 {
				obs.State, obs.Evidence = "down", "No ICMP reply"
			} else {
				obs.Evidence = "Ping unavailable or failed (check iputils and permissions)"
			}
		}
	} else {
		obs.State, obs.Evidence = snmpPort(ctx, ch)
	}
	last, err := verifyRoute(ctx, ch)
	if err != nil || first != last {
		obs.State, obs.Evidence, obs.RTTMs = "unknown", "Route changed or could not be verified after probe", nil
		return
	}
	obs.Evidence += "; via " + gatewayLabel(first.Gateway) + " (" + first.Dev + ")"
	return
}
