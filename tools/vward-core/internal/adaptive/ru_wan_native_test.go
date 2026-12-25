package adaptive

import (
	"slices"
	"strings"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

func TestRUWANPreviewFromNative(t *testing.T) {
	const wan = "PPPoE0"
	const start = "interface PPPoE0\n!\n"
	const vpn = "object-group fqdn OwnerVPN\n include media.example.ru\n!\ndns-proxy\n route object-group OwnerVPN OpkgTun0\n!\n"
	for _, tc := range []struct {
		name, config, want string
		missingRoutes      bool
		wantExclusion      string
	}{
		{name: "ready on clean model", config: start, want: "candidate"},
		{name: "preserve explicit VPN", config: start + vpn, want: "candidate", wantExclusion: "media.example.ru"},
		{name: "no read", config: start, missingRoutes: true, want: "unknown"},
		{name: "no WAN", config: "", want: "unknown"},
		{name: "own group not proved", config: start + "object-group fqdn VwardRUWAN\n include test.ru\n!\n", want: "conflict"},
		{name: "legacy automatic conflict", config: start + strings.ReplaceAll(vpn, "OwnerVPN", "AdaptiveAuto"), want: "conflict"},
		{name: "all RU assigned elsewhere", config: start + strings.ReplaceAll(vpn, "media.example.ru", "*.ru"), want: "conflict"},
		{name: "DNS override", config: start + "dns-proxy\n https upstream https://resolver.example.com/dns-query dnsm on OpkgTun0 domain example.ru\n!\n", want: "conflict"},
		{name: "unbound reference", config: start + "dns-proxy\n route object-group VwardRUWAN OpkgTun0\n!\n", want: "conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := ndm.ParseRunning(tc.config)
			if tc.missingRoutes {
				m.Read["routes"] = false
			}
			before := m.Fingerprint("group:OwnerVPN") + m.Fingerprint("route:OwnerVPN")
			got := PreviewRUWAN(m, wan)
			if got.State != tc.want {
				t.Fatalf("got %+v, want %s", got, tc.want)
			}
			if got.State != "candidate" {
				if len(got.Steps) != 0 {
					t.Fatalf("unsafe partial plan: %+v", got)
				}
				return
			}
			if tc.wantExclusion != "" && !slices.Contains(got.Excluded, tc.wantExclusion) {
				t.Fatalf("explicit VPN not excluded: %+v", got)
			}
			post := m.Clone()
			for _, step := range got.Steps {
				if err := post.Apply(step.Cmd); err != nil {
					t.Fatal(err)
				}
			}
			if post.Fingerprint("group:OwnerVPN")+post.Fingerprint("route:OwnerVPN") != before {
				t.Fatal("foreign VPN changed")
			}
			routes := post.RoutesOf(RUWANGroup)
			if len(routes) != 1 || routes[0].Target != wan ||
				!slices.Contains(post.Groups[RUWANGroup].Include, "ru") ||
				!slices.Contains(post.Groups[RUWANGroup].Include, "xn--p1ai") {
				t.Fatalf("missing modeled WAN route/suffixes: %+v", routes)
			}
			for i := len(got.Steps) - 1; i >= 0; i-- {
				if err := post.Apply(got.Steps[i].Undo); err != nil {
					t.Fatal(err)
				}
			}
			if post.Groups[RUWANGroup] != nil || len(post.RoutesOf(RUWANGroup)) != 0 ||
				post.Fingerprint("group:OwnerVPN")+post.Fingerprint("route:OwnerVPN") != before {
				t.Fatal("undo did not restore the starting configuration")
			}
		})
	}
}
