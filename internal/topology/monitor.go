package topology

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

type Monitor struct {
	cfg          Config
	mu           sync.RWMutex
	observations map[string]Observation
	samples      map[string][]Observation
}

func New(cfg Config) *Monitor {
	return &Monitor{cfg: cfg, observations: make(map[string]Observation), samples: make(map[string][]Observation)}
}
func (m *Monitor) Start(ctx context.Context) {
	for _, check := range m.cfg.Checks {
		if !check.Enabled {
			continue
		}
		go func(ch Check) {
			ticker := time.NewTicker(time.Duration(m.cfg.IntervalMs) * time.Millisecond)
			defer ticker.Stop()
			for {
				obs := probe(ctx, ch)
				m.mu.Lock()
				m.observations[ch.ID] = obs
				samples := m.samples[ch.ID]
				cutoff := obs.ObservedAt - 300000
				i := 0
				for i < len(samples) && samples[i].ObservedAt < cutoff {
					i++
				}
				m.samples[ch.ID] = append(samples[i:], obs)
				m.mu.Unlock()
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}(check)
	}
}

type Statistics struct {
	Count    int      `json:"count"`
	Unknown  int      `json:"unknown"`
	LossPct  *float64 `json:"lossPct,omitempty"`
	AvgRTTMs *float64 `json:"avgRttMs,omitempty"`
}

func stats(samples []Observation, now int64) Statistics {
	var s Statistics
	var loss, received, rtts int
	var total float64
	for _, o := range samples {
		if now-o.ObservedAt > 300000 {
			continue
		}
		s.Count++
		switch o.State {
		case "down":
			loss++
		case "up", "degraded":
			received++
			if o.RTTMs != nil {
				rtts++
				total += *o.RTTMs
			}
		default:
			s.Unknown++
		}
	}
	if loss+received > 0 {
		v := 100 * float64(loss) / float64(loss+received)
		s.LossPct = &v
	}
	if rtts > 0 {
		v := total / float64(rtts)
		s.AvgRTTMs = &v
	}
	return s
}
func (m *Monitor) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if m == nil {
		json.NewEncoder(w).Encode(map[string]bool{"configured": false})
		return
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	// Never expose secret environment variable names or values in JSON.
	cfg := m.cfg
	cfg.Checks = append([]Check(nil), cfg.Checks...)
	for i := range cfg.Checks {
		cfg.Checks[i].CommunityEnv = ""
	}
	now := time.Now().UnixMilli()
	statistics := make(map[string]Statistics)
	for _, ch := range cfg.Checks {
		if ch.Kind == "icmp" {
			statistics[ch.ID] = stats(m.samples[ch.ID], now)
		}
	}
	json.NewEncoder(w).Encode(map[string]any{
		"configured": true, "config": cfg, "observations": m.observations, "statistics": statistics, "now": now,
	})
}
