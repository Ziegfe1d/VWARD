package adaptive

import (
	"context"
	"net"
	"strings"
	"time"
)

// Taking names out of the group again, the route reconciler's rule: a name Autopodbor added is
// checked directly now and then; it leaves the group after 3 direct checks in a row that
// opened, at least 4 minutes apart. A failed check or one that could not tell starts over.
//
// A name that does not open directly is checked through the VPN too (owner's journal
// 12.11.2026: names with no HTTPS at all, such as a tracker or FTP mirror, stayed in the
// VPN for good). It leaves the group after 3 such checks in a row, at least 4 minutes apart,
// that opened through neither path - and only while the VPN itself works: its control sites
// must open through it, else nothing is counted (a tunnel that is down proves nothing about a
// site). «Could not check» through the VPN counts nothing either.

type ReconcileConfig struct {
	RequireLocalDNS bool
	LocalProofEpoch int64
	Every           time.Duration // a name is checked again after this
	Batch           int           // names checked per round
	Threshold       int           // checks in a row before removal (direct opened; or neither path)
	MinGap          time.Duration // between two counted checks
	TunnelDev       string        // the VPN's device ("": the VPN is not checked, as before fix.39)
	VPNControl      []string      // sites that must open through the VPN for a VPN failure to count
	// DNSBlock: the sandbox «Обход блокировки по имени» (16.11.2026) also for the names in the group: one
	// the router's DNS has no address for (whatsapp.com, gw.amnezia.org on the owner's router: in the group,
	// yet devices get no address) is asked through the tunnel and checked through the VPN - only told
	// (event SANDBOX_DNS_BLOCK), nothing changes. nil: off.
	DNSBlock func() bool
}

func DefaultReconcile() ReconcileConfig {
	return ReconcileConfig{Every: 30 * time.Minute, Batch: 8, Threshold: 3, MinGap: 4 * time.Minute,
		VPNControl: []string{"www.google.com", "github.com", "cloudflare.com"}}
}

// ReconcileEvent of one name. VPN_DOWN (host "-") says the round could not count VPN failures.
type ReconcileEvent struct {
	Host   string
	Event  string // DIRECT_CONFIRM | DIRECT_FAIL | DIRECT_UNKNOWN | REMOVE | VPN_FAIL | DROP | VPN_DOWN | SANDBOX_DNS_BLOCK
	Streak int    // direct successes in a row; for VPN_FAIL and DROP - failures of both paths
	Why    string
}

// LocalDNSProber is deliberately separate from tunnel/public lookup.
type LocalDNSProber interface {
	LookupLocal(context.Context, string) ([]net.IP, error)
}

func localDNSAvailable(ips []net.IP, err error) bool {
	if err != nil || len(ips) == 0 {
		return false
	}
	v4 := false
	for _, ip := range ips {
		if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLoopback() || ip.IsUnspecified() {
			return false
		}
		if v := ip.To4(); v != nil {
			// RFC6598 CGN and reserved Class-E / zero net are not public destinations.
			if v[0] == 0 || v[0] >= 240 || (v[0] == 100 && v[1] >= 64 && v[1] <= 127) {
				return false
			}
			v4 = true
		} else if len(ip) != net.IPv6len || ip[0]&0xe0 != 0x20 {
			return false
		}
	}
	return v4
}

// Reconcile checks the due owned names and returns the ones to take out: REMOVE (opens
// directly again) and DROP (opens through neither path).
func Reconcile(ctx context.Context, o *Owned, p Prober, wanDev string, rc ReconcileConfig, now time.Time) ([]string, []ReconcileEvent) {
	var remove []string
	var ev []ReconcileEvent
	// The VPN's control sites: asked once a round, only when a name needs the answer.
	vpnAsked, vpnWorks := false, false
	vpnOK := func() bool {
		if !vpnAsked {
			vpnAsked = true
			for _, c := range rc.VPNControl {
				if p.Probe(ctx, c, rc.TunnelDev).verifiedVerdict() == Open {
					vpnWorks = true
					break
				}
			}
			if !vpnWorks {
				ev = append(ev, ReconcileEvent{"-", "VPN_DOWN", 0, "the control sites do not open through the VPN: its failures are not counted"})
			}
		}
		return vpnWorks
	}
	for _, h := range o.Due(now, rc.Every, rc.Batch) {
		n := o.Names[h]
		n.Checked = now
		if ntpPool(h) {
			n.Streak, n.LastOK, n.VPNFail, n.LastVPNFail = 0, time.Time{}, 0, time.Time{}
			n.Why = ntpUnchecked
			ev = append(ev, ReconcileEvent{h, string(ProtocolUnchecked), 0, ntpUnchecked})
			continue
		}
		lp, hasLocal := p.(LocalDNSProber)
		if rc.RequireLocalDNS || hasLocal {
			var ips []net.IP
			var err error
			if hasLocal {
				ips, err = lp.LookupLocal(ctx, h)
			}
			if !hasLocal || !localDNSAvailable(ips, err) {
				n.LocalDNSHold = true
				ev = append(ev, ReconcileEvent{h, "LOCAL_DNS_HOLD", n.Streak, "local resolver unavailable or answer unverified"})
				continue
			}
			// A restarted process or any unverified DNS answer invalidates old eligibility.
			// Preserve historical counters on failure itself; start a new sequence only
			// once the local resolver has returned usable evidence.
			if n.LocalDNSHold || (rc.LocalProofEpoch != 0 && n.LocalProofEpoch != rc.LocalProofEpoch) {
				n.Streak, n.LastOK, n.VPNFail, n.LastVPNFail = 0, time.Time{}, 0, time.Time{}
			}
			n.LocalDNSHold = false
			n.LocalProofEpoch = rc.LocalProofEpoch
		}
		// Stale historical successes cannot make a fresh direct confirmation.
		if rc.RequireLocalDNS {
			if n.LastOK.After(now) || now.Sub(n.LastOK) > 2*rc.Every {
				n.Streak, n.LastOK = 0, time.Time{}
			}
			if n.LastVPNFail.After(now) || now.Sub(n.LastVPNFail) > 2*rc.Every {
				n.VPNFail, n.LastVPNFail = 0, time.Time{}
			}
		}
		var r ProbeResult
		if n.DNSVia != "" && n.DNSVia == rc.TunnelDev && rc.DNSBlock != nil && rc.DNSBlock() {
			// The router can already answer through the installed binding. An
			// ISP-side check must resolve independently before counting as direct.
			r = ProbeResult{Unknown, "direct DNS not independently confirmed"}
			if tr, ok := p.(TunnelResolver); ok && wanDev != "" {
				if ips := tr.LookupVia(ctx, h, wanDev); len(ips) > 0 {
					r = tr.ProbeAt(ctx, h, wanDev, ips)
				}
			}
		} else {
			r = p.Probe(ctx, h, wanDev)
		}
		// A direct 403 or a certificate not for this name that the VPN answers properly is no
		// «opens directly» (fix.39.2): the name stays, as for a direct failure.
		if r.Verdict == Open && Suspect(r) && rc.TunnelDev != "" {
			v := p.Probe(ctx, h, rc.TunnelDev)
			if RefusedHere(r, v) {
				n.Streak, n.LastOK, n.VPNFail, n.LastVPNFail = 0, time.Time{}, 0, time.Time{}
				n.Why = r.Why + " refused"
				ev = append(ev, ReconcileEvent{h, "DIRECT_FAIL", 0, r.Why + " refused; vpn: " + v.Why})
				continue
			}
			// fix.39.5 (owner's journal 16.11.2026): the VPN did not answer, so a 403 or a foreign
			// certificate cannot be told from a refusal - not counted as «opens directly».
			if v.verifiedVerdict() != Open {
				// A mismatched certificate invalidates evidence from that path.
				// Keep the pre-existing policy for a 403 with a missing VPN reply.
				if WrongCert(r) || WrongCert(v) {
					n.Streak, n.LastOK, n.VPNFail, n.LastVPNFail = 0, time.Time{}, 0, time.Time{}
					n.Why = r.Why
				}
				ev = append(ev, ReconcileEvent{h, "DIRECT_UNKNOWN", 0, r.Why + "; vpn: " + v.Why + " (not counted)"})
				continue
			}
		}
		// A response from a different TLS identity is not proof that the
		// requested site opens directly. This also applies when the tunnel
		// is absent or answers with another mismatched certificate.
		if WrongCert(r) {
			n.Streak, n.LastOK, n.VPNFail, n.LastVPNFail = 0, time.Time{}, 0, time.Time{}
			n.Why = r.Why
			ev = append(ev, ReconcileEvent{h, "DIRECT_UNKNOWN", 0, r.Why + " (certificate mismatch; not counted)"})
			continue
		}
		switch r.Verdict {
		case Open:
			n.VPNFail, n.LastVPNFail = 0, time.Time{}
			if !n.LastOK.IsZero() && now.Sub(n.LastOK) < rc.MinGap {
				continue
			}
			n.Streak++
			n.LastOK = now
			if n.Streak >= rc.Threshold {
				remove = append(remove, h)
				ev = append(ev, ReconcileEvent{h, "REMOVE", n.Streak, r.Why})
			} else {
				ev = append(ev, ReconcileEvent{h, "DIRECT_CONFIRM", n.Streak, r.Why})
			}
		case Blocked:
			n.Streak, n.LastOK = 0, time.Time{}
			n.Why = r.Why
			if rc.TunnelDev == "" {
				ev = append(ev, ReconcileEvent{h, "DIRECT_FAIL", 0, r.Why})
				continue
			}
			v := p.Probe(ctx, h, rc.TunnelDev)
			switch {
			case WrongCert(v):
				n.VPNFail, n.LastVPNFail = 0, time.Time{}
				n.Why = "direct: " + r.Why + "; vpn: " + v.Why
				ev = append(ev, ReconcileEvent{h, "DIRECT_UNKNOWN", 0, n.Why})
			case v.Verdict == Open:
				n.VPNFail, n.LastVPNFail = 0, time.Time{}
				ev = append(ev, ReconcileEvent{h, "DIRECT_FAIL", 0, r.Why})
			case v.Verdict == Blocked && vpnOK():
				if !n.LastVPNFail.IsZero() && now.Sub(n.LastVPNFail) < rc.MinGap {
					continue
				}
				n.VPNFail++
				n.LastVPNFail = now
				why := "direct: " + r.Why + "; vpn: " + v.Why
				if n.VPNFail >= rc.Threshold {
					remove = append(remove, h)
					ev = append(ev, ReconcileEvent{h, "DROP", n.VPNFail, why})
				} else {
					ev = append(ev, ReconcileEvent{h, "VPN_FAIL", n.VPNFail, why})
				}
			default:
				// The VPN could not be checked or does not work now: the name stays, nothing counted.
				ev = append(ev, ReconcileEvent{h, "DIRECT_FAIL", 0, r.Why})
			}
		default:
			// Filtered by DNS (0.0.0.0): the same DNS answers through VPN, so VPN gives nothing -
			// out of the group (ad.doubleclick.net in the owner's autopick, 12.11.2026).
			if r.Why == "dns blocked" {
				remove = append(remove, h)
				ev = append(ev, ReconcileEvent{h, "REMOVE", n.Streak, r.Why})
				continue
			}
			n.Streak, n.LastOK = 0, time.Time{}
			ev = append(ev, ReconcileEvent{h, "DIRECT_UNKNOWN", 0, r.Why})
			if r.Why == "no address" && rc.DNSBlock != nil && rc.DNSBlock() && rc.TunnelDev != "" && AdName(h) == "" {
				if tr, ok := p.(TunnelResolver); ok {
					if ips := tr.LookupVia(ctx, h, rc.TunnelDev); len(ips) > 0 {
						if v := tr.ProbeAt(ctx, h, rc.TunnelDev, ips); v.Verdict == Open && HTTPCode(v.Why) != "" && !WrongCert(v) {
							ev = append(ev, ReconcileEvent{h, "SANDBOX_DNS_BLOCK", 0, strings.TrimPrefix(h, "www.") + "|in the group, the router's DNS has no address; through the tunnel " + ips[0].String() + "; vpn: " + v.Why})
							if confirmedMissing(ctx, p, h) {
								ev = append(ev, ReconcileEvent{h, "DNS_AUTO_CONFIRMED", 0, ""})
							}
						}
					}
				}
			}
		}
	}
	return remove, ev
}
