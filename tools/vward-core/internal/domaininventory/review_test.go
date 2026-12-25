package domaininventory

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const yGroup = `{"LegacyY":{"include":["youtube.test","facebook.test"],"exclude":["x.youtube.test"]},"LegacyF":{"include":["facebook.test"],"exclude":["private.facebook.test"]}}`
const yRoutes = `{"route":[{"object-group":"LegacyY","interface":"VPNTun","auto":true},{"object-group":"LegacyF","interface":"WAN","auto":true}]}`
const ySaved = "! $$$ Model: Fixture\n! $$$ Agent: Fixture\n! $$$ Version: 5.1\nsystem\n hostname PRIVATE\n!\ninterface WAN\n!\nobject-group fqdn LegacyY\n include youtube.test\n include facebook.test\n exclude x.youtube.test\n!\nobject-group fqdn LegacyF\n include facebook.test\n exclude private.facebook.test\n!\ndns-proxy\n route object-group LegacyY VPNTun auto\n route object-group LegacyF WAN auto\n!\nowner foreign LegacyF\n!\n"

func TestNativeReviewScenarios(t *testing.T) {
	for _, tc := range []struct{ name, groups, saved, g2, r2, h, reason, src, dst string }{
		{"match", yGroup, ySaved, yGroup, yRoutes, "facebook.test", "reference_and_forwarding_inventory_unverified", "exact", "explicit_exclusion_overlap"},
		{"parent", yGroup, ySaved, yGroup, yRoutes, "service.facebook.test", "reference_and_forwarding_inventory_unverified", "parent_covers", "parent_covers"},
		{"unknown", yGroup, ySaved, yGroup, yRoutes, "unknown.test", "reference_and_forwarding_inventory_unverified", "not_observed", "not_observed"},
		{"excluded", yGroup, ySaved, yGroup, yRoutes, "private.facebook.test", "reference_and_forwarding_inventory_unverified", "parent_covers", "explicit_exclusion_overlap"},
		{"missing_saved_end", yGroup, strings.TrimSuffix(ySaved, "!\n"), yGroup, yRoutes, "facebook.test", "saved_frame_unverified", "", ""},
		{"changed_member_same_counts", yGroup, ySaved, strings.Replace(yGroup, "youtube.test", "not-youtube.test", 1), yRoutes, "facebook.test", "running_changed", "", ""},
		{"changed_route", yGroup, ySaved, yGroup, strings.Replace(yRoutes, "VPNTun", "WAN", 1), "facebook.test", "running_changed", "", ""},
		{"missing_running_quote", strings.TrimSuffix(yGroup, "}"), ySaved, yGroup, yRoutes, "facebook.test", "running_unverified", "", ""},
		{"unknown_group_attribute", strings.Replace(yGroup, `"LegacyY":{`, `"LegacyY":{"branch":true,`, 1), ySaved, yGroup, yRoutes, "facebook.test", "running_unverified", "", ""},
		{"unknown_route_attribute", yGroup, ySaved, yGroup, strings.Replace(yRoutes, `"auto":true`, `"auto":true,"future":false`, 1), "facebook.test", "reread_unverified", "", ""},
		{"duplicate_native_key", strings.Replace(yGroup, `"LegacyY":`, `"LegacyY":{},"LegacyY":`, 1), ySaved, yGroup, yRoutes, "facebook.test", "running_unverified", "", ""},
		{"saved_diff", yGroup, strings.Replace(ySaved, "VPNTun", "WAN", 1), yGroup, yRoutes, "facebook.test", "saved_scope_differs", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := 0
			r := review(context.Background(), []string{"LegacyY", "LegacyF", tc.h}, func(ctx context.Context, key string) ([]byte, error) {
				p := []string{tc.groups, yRoutes, tc.saved, tc.g2, tc.r2}[i]
				i++
				return []byte(p), nil
			})
			if r.Reason != tc.reason || r.Write || r.Refs || r.Route {
				t.Fatal(r)
			}
			if tc.src != "" {
				if r.State != "observed" || r.Source.State != tc.src || r.Destination.State != tc.dst || r.Destination.Other != 1 {
					t.Fatal(r, r.Source, r.Destination)
				}
				b, _ := json.Marshal(r)
				for _, secret := range []string{"PRIVATE", "youtube.test", "facebook.test", "LegacyY", "LegacyF", "VPNTun"} {
					if strings.Contains(string(b), secret) {
						t.Fatal("sensitive source data returned")
					}
				}
			} else if r.State != "hold" || r.Source != nil || r.Destination != nil {
				t.Fatal(r)
			}
		})
	}
}
func TestNativeWireOnDemandOnly(t *testing.T) {
	curl, e := exec.LookPath("curl")
	if e != nil {
		t.Skip("curl unavailable")
	}
	var mu sync.Mutex
	var calls []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/rci/object-group/fqdn":
			fmt.Fprint(w, yGroup)
		case "/rci/dns-proxy":
			fmt.Fprint(w, yRoutes)
		default:
			t.Errorf("unexpected HTTP verb/path")
			http.Error(w, "no", 404)
		}
	}))
	defer s.Close()
	d := t.TempDir()
	f := filepath.Join(d, "flash")
	if e = os.WriteFile(f, []byte(ySaved), 0600); e != nil {
		t.Fatal(e)
	}
	nd := filepath.Join(d, "ndmc")
	log := filepath.Join(d, "calls")
	body := "#!/bin/sh\n[ \"$#\" = 2 ] && [ \"$1\" = '-c' ] && [ \"$2\" = 'more flash:startup-config' ] || exit 33\nprintf 'read-flash\\n' >>'" + log + "'\ncat '" + f + "'\n"
	if e = os.WriteFile(nd, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	c := readNativeAt(curl, nd, s.URL+"/rci/")
	res := review(context.Background(), []string{"LegacyY", "LegacyF", "service.facebook.test"}, c)
	if res.State != "observed" || res.Write || res.Refs || res.Route {
		t.Fatal(res)
	}
	x, e := os.ReadFile(log)
	if e != nil || string(x) != "read-flash\n" {
		t.Fatal(x, e)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(calls, []string{"GET /rci/object-group/fqdn", "GET /rci/dns-proxy", "GET /rci/object-group/fqdn", "GET /rci/dns-proxy"}) {
		t.Fatal(calls)
	}
}
func TestVivaFrameEvidenceRemainsNonAuthoritative(t *testing.T) {
	body := "! $$$ Model: Fixture\n! $$$ Version: 5.1\n! $$$ Agent: Fixture\nsystem\n!\ninterface WAN\n!\nobject-group fqdn Domain-list25\n"
	list := []string{}
	for k := 0; k < 175; k++ {
		h := fmt.Sprintf("fixture%d.example", k)
		list = append(list, h)
		body += " include " + h + "\n"
	}
	body += "!\ndns-proxy\n route object-group Domain-list25 WAN auto\n!\nservice dns-proxy\n" // NO verified terminal frame, matching reported end_ok=0
	g, _ := json.Marshal(map[string]any{"Domain-list25": map[string]any{"include": list}})
	r := review(context.Background(), []string{"domain-list25"}, func(ctx context.Context, key string) ([]byte, error) {
		switch key {
		case "object-group/fqdn":
			return g, nil
		case "dns-proxy":
			return []byte(`{"route":[{"object-group":"Domain-list25","interface":"WAN","auto":true}]}`), nil
		case "saved":
			return []byte(body), nil
		}
		panic(key)
	})
	if r.Reason != "saved_frame_unverified" || r.Source != nil || r.Write {
		t.Fatal(r)
	}
}
func TestNoReferralOrRepeatOnFailure(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		delay bool
		why   string
		calls int
	}{{[]string{"bad\nname"}, false, "invalid_scope", 0}, {[]string{"Source", "source", "example.org"}, false, "invalid_scope", 0}, {[]string{"S", "D", "bad address"}, false, "invalid_scope", 0}, {[]string{"Pilot"}, true, "running_timeout", 1}} {
		calls := 0
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		r := review(ctx, tc.args, func(c context.Context, k string) ([]byte, error) { calls++; <-c.Done(); return nil, c.Err() })
		cancel()
		if r.Reason != tc.why || calls != tc.calls || r.Write {
			t.Fatal(r, calls)
		}
	}
}

func TestNativeRedirectCannotProveCurrentFrame(t *testing.T) {
	curl, e := exec.LookPath("curl")
	if e != nil {
		t.Skip("curl unavailable")
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(302); fmt.Fprint(w, yGroup) }))
	defer s.Close()
	c := readNativeAt(curl, "/fixture/not-invoked", s.URL+"/rci/")
	b, e := c(context.Background(), "object-group/fqdn")
	if e == nil || len(b) != 0 {
		t.Fatal("redirect treated as current configuration")
	}
}
