package adaptive

import (
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"strings"
	"testing"
)

func TestNativeRouteSummaryTruthful(t *testing.T) {
	cfg := "object-group fqdn Video\n include media.example.ru\n!\nobject-group fqdn VwardRUWAN\n include ru\n include xn--p1ai\n exclude media.example.ru\n!\ndns-proxy\n route object-group Video OpkgTun0 auto reject\n route object-group VwardRUWAN PPPoE0\n!\n"
	for _, tc := range []struct{ cfg, want string }{
		{cfg, "ru_config=root_scope_observed"},
		{strings.ReplaceAll(cfg, " exclude media.example.ru\n", ""), "ru_config=overlap_hold"},
		{strings.ReplaceAll(cfg, "PPPoE0", "OpkgTun0"), "ru_config=target_hold"},
		{strings.ReplaceAll(cfg, " route object-group Video OpkgTun0 auto reject\n", " route object-group Missing OpkgTun0 auto reject\n"), "dangling=1"},
	} {
		got := NativeRouteSummary(ndm.ParseRunning(tc.cfg))
		if !strings.Contains(got, tc.want) || !strings.Contains(got, "saved=unverified effective=not_checked client_path=unverified") {
			t.Errorf("got %s expected %s", got, tc.want)
		}
	}
	if got := NativeRouteSummary(nil); !strings.Contains(got, "config=unread") {
		t.Errorf("nil: %s", got)
	}
}
