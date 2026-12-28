package main

import (
	"context"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const auditGoodConfig = "!\nobject-group fqdn Auto_Domains\n!\ndns-proxy\n route object-group Auto_Domains OpkgTun0 auto\n!\n"

func auditNDMC(t *testing.T, conf string) (string, string) {
	p := t.TempDir()
	f := filepath.Join(p, "config")
	log := filepath.Join(p, "calls")
	if e := os.WriteFile(f, []byte(conf), 0600); e != nil {
		t.Fatal(e)
	}
	n := filepath.Join(p, "ndmc")
	body := "#!/bin/sh\nprintf '%s\\n' \"$2\" >> '" + log + "'\ncase \"$2\" in 'show running-config') cat '" + f + "';; esac\n"
	if e := os.WriteFile(n, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	return n, log
}
func auditWrites(log string) string { b, _ := os.ReadFile(log); return string(b) }
func TestAuditRouteTruncatedHold(t *testing.T) {
	conf := auditGoodConfig + strings.Repeat("x", 70000) + "\n!\nobject-group fqdn protect\n include example.com\n!\ndns-proxy\n route object-group protect ISP auto\n!\n"
	ndmc, log := auditNDMC(t, conf)
	ok, e := appendDomain(context.Background(), ndmc, "Auto_Domains", "OpkgTun0", "www.example.com")
	calls := auditWrites(log)
	if ok || strings.Contains(calls, " include www.example.com") {
		t.Fatalf("truncated read accepted, changed native state: ok=%v err=%v calls=%q", ok, e, calls)
	}
}
func TestAuditConflictingRouteHold(t *testing.T) {
	conf := strings.Replace(auditGoodConfig, " route object-group Auto_Domains OpkgTun0 auto", " route object-group Auto_Domains ISP auto\n route object-group Auto_Domains OpkgTun0 auto", 1)
	ndmc, log := auditNDMC(t, conf)
	ok, e := appendDomain(context.Background(), ndmc, "Auto_Domains", "OpkgTun0", "www.example.com")
	calls := auditWrites(log)
	if ok || strings.Contains(calls, " include www.example.com") {
		t.Fatalf("conflicting duplicate target accepted: ok=%v err=%v calls=%q", ok, e, calls)
	}
}
func TestAuditReadbackRequired(t *testing.T) {
	ndmc, log := auditNDMC(t, auditGoodConfig)
	ok, e := appendDomain(context.Background(), ndmc, "Auto_Domains", "OpkgTun0", "www.example.com")
	if ok {
		t.Fatalf("reported success while mock NDM returned unchanged authoritative config: ok=%v err=%v calls=%q", ok, e, auditWrites(log))
	}
}
func TestAuditNDMNotFound(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ndmc")
	if e := os.WriteFile(p, []byte("#!/bin/sh\necho 'Core::Configurator: not found: show/foo'\nexit 0\n"), 0700); e != nil {
		t.Fatal(e)
	}
	out, e := nativeCommand(context.Background(), p, "show foo")
	if e == nil {
		t.Fatalf("accepted known error text with exit0: %q", out)
	}
}
func TestAuditMalformedIPv4Length(t *testing.T) {
	f := auditFrame(auditDNS("example.com"))
	binary.BigEndian.PutUint16(f[16:18], 20)
	if got := packetDNS(f, net.IPv4(127, 0, 0, 1)); got != "" {
		t.Fatalf("invalid IP total length 20 with UDP payload accepted: %s", got)
	}
}

func auditDNS(name string) []byte {
	b := make([]byte, 12)
	binary.BigEndian.PutUint16(b[4:6], 1)
	for _, l := range strings.Split(name, ".") {
		b = append(b, byte(len(l)))
		b = append(b, l...)
	}
	return append(b, 0, 0, 1, 0, 1)
}
func auditFrame(dns []byte) []byte {
	p := make([]byte, 14+20+8+len(dns))
	binary.BigEndian.PutUint16(p[12:14], 0x0800)
	p[14] = 0x45
	binary.BigEndian.PutUint16(p[16:18], uint16(len(p)-14))
	p[23] = 17
	copy(p[30:34], []byte{127, 0, 0, 1})
	binary.BigEndian.PutUint16(p[36:38], 53)
	binary.BigEndian.PutUint16(p[38:40], uint16(8+len(dns)))
	copy(p[42:], dns)
	return p
}

func TestAuditConfirmedAppend(t *testing.T) {
	p := t.TempDir()
	f := filepath.Join(p, "config")
	log := filepath.Join(p, "calls")
	n := filepath.Join(p, "ndmc")
	if e := os.WriteFile(f, []byte(auditGoodConfig), 0600); e != nil {
		t.Fatal(e)
	}
	body := "#!/bin/sh\nprintf '%s\\n' \"$2\" >> '" + log + "'\ncase \"$2\" in 'show running-config') cat '" + f + "';; 'object-group fqdn Auto_Domains include www.example.com') sed -i '/object-group fqdn Auto_Domains$/a\\ include www.example.com' '" + f + "';; esac\n"
	if e := os.WriteFile(n, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	ok, e := appendDomain(context.Background(), n, "Auto_Domains", "OpkgTun0", "WWW.Example.COM.")
	if !ok || e != nil {
		t.Fatalf("expected verified save: %v %v %q", ok, e, auditWrites(log))
	}
	want := "show running-config\nobject-group fqdn Auto_Domains include www.example.com\nshow running-config\nsystem configuration save\n"
	if got := auditWrites(log); got != want {
		t.Fatalf("unexpected transactions: %q", got)
	}
	ok, e = appendDomain(context.Background(), n, "Auto_Domains", "OpkgTun0", "www.example.com")
	if ok || e != nil || !strings.HasSuffix(auditWrites(log), "system configuration save\nshow running-config\n") {
		t.Fatal("duplicate append was not suppressed")
	}
}
func TestAuditDuplicateGroupHold(t *testing.T) {
	cfg := "object-group fqdn Auto_Domains\n!\n" + auditGoodConfig
	n, l := auditNDMC(t, cfg)
	ok, e := appendDomain(context.Background(), n, "Auto_Domains", "OpkgTun0", "example.com")
	if ok || e == nil || auditWrites(l) != "show running-config\n" {
		t.Fatalf("duplicate group result %v %v %q", ok, e, auditWrites(l))
	}
}
func TestAuditReadbackNoSave(t *testing.T) {
	n, l := auditNDMC(t, auditGoodConfig)
	ok, e := appendDomain(context.Background(), n, "Auto_Domains", "OpkgTun0", "example.com")
	if ok || e == nil || strings.Contains(auditWrites(l), "system configuration save") {
		t.Fatalf("unconfirmed write saved %v %v %q", ok, e, auditWrites(l))
	}
}
func TestAuditPackets(t *testing.T) {
	q := auditDNS("example.com")
	f := auditFrame(q)
	if got := packetDNS(f, net.IPv4(127, 0, 0, 1)); got != "example.com" {
		t.Fatal(got)
	}
	f2 := append([]byte(nil), f...)
	binary.BigEndian.PutUint16(f2[38:40], uint16(len(f2)))
	if got := packetDNS(f2, net.IPv4(127, 0, 0, 1)); got != "" {
		t.Fatal("oversized UDP accepted", got)
	}
	v6 := make([]byte, 54+8+len(q))
	binary.BigEndian.PutUint16(v6[12:14], 0x86dd)
	v6[14] = 0x60
	v6[20] = 17
	dst := net.ParseIP("::1")
	copy(v6[38:54], dst)
	binary.BigEndian.PutUint16(v6[18:20], uint16(len(v6)-54))
	binary.BigEndian.PutUint16(v6[56:58], 53)
	binary.BigEndian.PutUint16(v6[58:60], uint16(len(v6)-54))
	copy(v6[62:], q)
	if got := packetDNS(v6, dst); got != "example.com" {
		t.Fatal("valid IPv6", got)
	}
	binary.BigEndian.PutUint16(v6[18:20], 8)
	if got := packetDNS(v6, dst); got != "" {
		t.Fatal("truncated IPv6 payload accepted", got)
	}
}
