package topology

import (
	"context"
	"crypto/rand"
	"encoding/asn1"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"time"
)

// Read-only SNMPv2c GET for exactly one ifOperStatus instance.
// UDP is connected and source-bound. Community strings stay server-side.
type snmpMessage struct {
	Version   int
	Community []byte
	PDU       asn1.RawValue
}
type varBind struct {
	OID   asn1.ObjectIdentifier
	Value asn1.RawValue
}
type snmpPDU struct {
	RequestID   int
	ErrorStatus int
	ErrorIndex  int
	Bindings    []varBind
}

func snmpRequest(id int, community []byte, oid asn1.ObjectIdentifier) ([]byte, error) {
	p, err := asn1.Marshal(snmpPDU{RequestID: id, Bindings: []varBind{{OID: oid, Value: asn1.NullRawValue}}})
	if err != nil {
		return nil, err
	}
	var seq asn1.RawValue
	if _, err = asn1.Unmarshal(p, &seq); err != nil {
		return nil, err
	}
	return asn1.Marshal(snmpMessage{Version: 1, Community: community, PDU: asn1.RawValue{Class: 2, Tag: 0, IsCompound: true, Bytes: seq.Bytes}})
}
func snmpResult(raw []byte, id int, community string, oid asn1.ObjectIdentifier) (int, error) {
	var msg snmpMessage
	rest, err := asn1.Unmarshal(raw, &msg)
	if err != nil || len(rest) != 0 || msg.Version != 1 || string(msg.Community) != community || msg.PDU.Class != 2 || msg.PDU.Tag != 2 || !msg.PDU.IsCompound {
		return 0, fmt.Errorf("invalid SNMP response")
	}
	wrapped, err := asn1.Marshal(asn1.RawValue{Tag: asn1.TagSequence, IsCompound: true, Bytes: msg.PDU.Bytes})
	if err != nil {
		return 0, err
	}
	var p snmpPDU
	rest, err = asn1.Unmarshal(wrapped, &p)
	if err != nil || len(rest) != 0 || p.RequestID != id || p.ErrorStatus != 0 || len(p.Bindings) != 1 || !p.Bindings[0].OID.Equal(oid) {
		return 0, fmt.Errorf("SNMP GET rejected or response mismatched")
	}
	var value int
	rest, err = asn1.Unmarshal(p.Bindings[0].Value.FullBytes, &value)
	if err != nil || len(rest) != 0 {
		return 0, fmt.Errorf("ifOperStatus not returned as integer")
	}
	return value, nil
}
func snmpPort(ctx context.Context, ch Check) (string, string) {
	community := os.Getenv(ch.CommunityEnv)
	if community == "" {
		return "unknown", "SNMP read-only community not configured"
	}
	var bytes [4]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "unknown", "SNMP request ID unavailable"
	}
	id := int(binary.BigEndian.Uint32(bytes[:]) & 0x7fffffff)
	// IF-MIB::ifOperStatus
	oid := asn1.ObjectIdentifier{1, 3, 6, 1, 2, 1, 2, 2, 1, 8, ch.IfIndex}
	req, err := snmpRequest(id, []byte(community), oid)
	if err != nil {
		return "unknown", "SNMP encoding failed"
	}
	dialer := net.Dialer{LocalAddr: &net.UDPAddr{IP: net.ParseIP(ch.SourceIP)}, Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "udp4", net.JoinHostPort(ch.Target, "161"))
	if err != nil {
		return "unknown", "SNMP connection unavailable"
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := conn.Write(req); err != nil {
		return "unknown", "SNMP send failed"
	}
	buf := make([]byte, 8192)
	n, err := conn.Read(buf)
	if err != nil {
		return "unknown", "SNMP response unavailable; physical link state not known"
	}
	status, err := snmpResult(buf[:n], id, community, oid)
	if err != nil {
		return "unknown", "SNMP response invalid or ifIndex not accessible"
	}
	return portStatus(status)
}
func portStatus(status int) (string, string) {
	switch status {
	case 1:
		return "up", "ifOperStatus: up"
	case 2:
		return "down", "ifOperStatus: down"
	case 6:
		return "down", "ifOperStatus: notPresent"
	case 7:
		return "down", "ifOperStatus: lowerLayerDown"
	default:
		return "unknown", fmt.Sprintf("ifOperStatus: %d", status)
	}
}
