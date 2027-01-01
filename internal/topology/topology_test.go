package topology

import (
	"context"
	"encoding/asn1"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestConfigExample(t *testing.T) {
	cfg, err := Load("../../topology-config/example.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Paths) != 4 || len(cfg.Physical.Chain) != 5 {
		t.Fatal("example topology incomplete")
	}
	cfg.Nodes[0].Requires = []string{cfg.Nodes[0].ID}
	if err := cfg.validate(); err == nil {
		t.Fatal("dependency cycle accepted")
	}
}
func TestRouteVerification(t *testing.T) {
	for _, tc := range []struct {
		name, raw, expected string
		valid               bool
	}{
		{"true", `[{"gateway":"192.0.2.1","dev":"eth0.11"}]`, "192.0.2.1", true},
		{"wrong ISP", `[{"gateway":"192.0.2.1","dev":"eth0.11"}]`, "198.51.100.1", false},
		{"direct", `[{"dev":"eth0.11","type":"unicast"}]`, "", true},
		{"no route", `[]`, "", false},
		{"invalid type", `[{"dev":"eth0.11","type":"blackhole"}]`, "", false},
		{"unexpected gateway", `[{"gateway":"192.0.2.1","dev":"eth0.11"}]`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseRoute([]byte(tc.raw), tc.expected)
			if (err == nil) != tc.valid {
				t.Fatalf("route validity: %v", err)
			}
		})
	}
}
func TestSnmpPacket(t *testing.T) {
	oid := asn1.ObjectIdentifier{1, 3, 6, 1, 2, 1, 2, 2, 1, 8, 9}
	req, err := snmpRequest(42, []byte("test"), oid)
	if err != nil {
		t.Fatal(err)
	}
	// Independently calculated BER: complete SNMPv2c GET for ifOperStatus.9.
	// OID = 2b 06 01 02 01 02 02 01 08 09.
	if got := fmt.Sprintf("%x", req); got != "3026020101040474657374a01b02012a0201000201003010300e060a2b0601020102020108090500" {
		t.Fatalf("unexpected GET encoding: %s", got)
	}
	// Construct a separate response with the requested indexed OID and verify match.
	enc, err := asn1.Marshal(1)
	if err != nil {
		t.Fatal(err)
	}
	p, err := asn1.Marshal(snmpPDU{RequestID: 42, Bindings: []varBind{{OID: oid, Value: asn1.RawValue{FullBytes: enc}}}})
	if err != nil {
		t.Fatal(err)
	}
	var seq asn1.RawValue
	if _, err := asn1.Unmarshal(p, &seq); err != nil {
		t.Fatal(err)
	}
	response, err := asn1.Marshal(snmpMessage{Version: 1, Community: []byte("test"), PDU: asn1.RawValue{Class: 2, Tag: 2, IsCompound: true, Bytes: seq.Bytes}})
	if err != nil {
		t.Fatal(err)
	}
	v, err := snmpResult(response, 42, "test", oid)
	if err != nil || v != 1 {
		t.Fatalf("bad response: %d %v", v, err)
	}
	if _, err := snmpResult(response, 43, "test", oid); err == nil {
		t.Fatal("wrong request ID accepted")
	}
	if _, err := snmpResult(response, 42, "wrong", oid); err == nil {
		t.Fatal("wrong community accepted")
	}
	if s, _ := portStatus(7); s != "down" {
		t.Fatal("lowerLayerDown must be down")
	}
	if s, _ := portStatus(4); s != "unknown" {
		t.Fatal("unknown port status misclassified")
	}
}
func TestStatsUnknownNotLoss(t *testing.T) {
	now := time.Now().UnixMilli()
	rtt := 1.5
	s := stats([]Observation{{State: "up", ObservedAt: now, RTTMs: &rtt}, {State: "unknown", ObservedAt: now}, {State: "down", ObservedAt: now}, {State: "down", ObservedAt: now - 400000}}, now)
	if s.Count != 3 || s.Unknown != 1 || s.LossPct == nil || *s.LossPct != 50 || s.AvgRTTMs == nil || *s.AvgRTTMs != 1.5 {
		t.Fatalf("bad rolling stats: %#v", s)
	}
}
func TestAPISnapshotNoSecret(t *testing.T) {
	cfg, err := Load("../../topology-config/example.json")
	if err != nil {
		t.Fatal(err)
	}
	m := New(cfg)
	r := httptest.NewRecorder()
	t.Setenv("SNMP_READ_COMMUNITY", "secret-test-value")
	m.ServeHTTP(r, httptest.NewRequest("GET", "/api/topology", nil))
	if strings.Contains(r.Body.String(), "SNMP_READ_COMMUNITY") || strings.Contains(r.Body.String(), "secret-test-value") {
		t.Fatal("community information leaked")
	}
	var reply struct {
		Configured bool
		Config     Config
	}
	if err := json.Unmarshal(r.Body.Bytes(), &reply); err != nil || !reply.Configured || len(reply.Config.Paths) != 4 {
		t.Fatalf("bad response: %v", err)
	}
}
func TestMonitorHeartbeat(t *testing.T) {
	cfg := Config{IntervalMs: 2000, Checks: []Check{{ID: "local", Kind: "local", Enabled: true, MaxAgeMs: 15000}}}
	m := New(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.RLock()
		o := m.observations["local"]
		m.mu.RUnlock()
		if o.State == "up" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("heartbeat not observed")
}
func TestLocalConfigWhenPresent(t *testing.T) {
	path := "../../topology-config/home-topology.local.json"
	if _, err := os.Stat(path); os.IsNotExist(err) {
		t.Skip("private local config not committed")
	}
	if _, err := Load(path); err != nil {
		t.Fatal(err)
	}
}
