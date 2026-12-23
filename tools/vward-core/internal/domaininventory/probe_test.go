package domaininventory

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const config = "! $$$ Model: Fixture\n! $$$ Version: 5.01.C.10.0-0\n! $$$ Agent: default\n" +
	"system\n hostname not-for-output\n!\n" +
	"interface GigabitEthernet1\n up\n!\n" +
	"object-group fqdn Pilot\n include www.example.org\n exclude excluded.example.org\n!\n" +
	"dns-proxy\n route object-group Pilot GigabitEthernet1 auto\n!\n" +
	"opkg object-group fqdn PILOT enable\n" +
	"service dns-proxy\n!\n"

func TestReadOnlyConfigPair(t *testing.T) {
	changed := strings.Replace(config, "www.example.org", "other.example.org", 1)
	for _, tc := range []struct {
		name, run, start, reread, reason string
	}{
		{"steady", config, config, config, ""},
		{"crlf", strings.ReplaceAll(config, "\n", "\r\n"), config, config, ""},
		{"running_changes", config, config, changed, "running_changed"},
		{"not_saved", config, changed, config, "running_startup_differ"},
		{"truncated", config, strings.TrimSuffix(config, "!\n"), config, "startup_bad_shape"},
		{"short", config, "!\n", config, "startup_bad_shape"},
		{"unframed", config, strings.TrimPrefix(config, "! $$$ Model: Fixture\n"), config, "startup_bad_shape"},
		{"success_with_cli_error", config, strings.Replace(config, "service dns-proxy", "Command::Base error[9]: incomplete", 1), config, "startup_bad_shape"},
		{"html", "<html>authentication</html>\n", config, config, "running_bad_shape"},
		{"unexpected_control", config, strings.Replace(config, "service dns-proxy", "\x1b service dns-proxy", 1), config, "startup_bad_shape"},
		{"bad_utf8", config, strings.Replace(config, "service dns-proxy", "\xffservice dns-proxy", 1), config, "startup_bad_shape"},
		{"oversize_read", config, strings.Repeat("x", maxBytes+1), config, "startup_limit"},
		{"oversize_line", config, strings.Replace(config, "service dns-proxy", strings.Repeat("x", maxLine+1), 1), config, "startup_limit"},
		{"oversize_lines", config, strings.Replace(config, "service dns-proxy", strings.Repeat("!\n", maxLines+1), 1), config, "startup_limit"},
		{"duplicate_case", config, strings.Replace(config, "service dns-proxy", "object-group fqdn PILOT\n include b.example.org", 1), config, "startup_bad_shape"},
		{"invalid_declaration", config, strings.Replace(config, "fqdn Pilot", "fqdn \"space name\"", 1), config, "startup_bad_shape"},
		{"invalid_member", config, strings.Replace(config, "include www.example.org", "unknown-future-operation www.example.org", 1), config, "startup_bad_shape"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := []view{}
			r := collect(context.Background(), "pilot", func(ctx context.Context, v view) ([]byte, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("unbounded read")
				}
				calls = append(calls, v)
				if v == startup {
					return []byte(tc.start), nil
				}
				if len(calls) > 1 {
					return []byte(tc.reread), nil
				}
				return []byte(tc.run), nil
			})
			if r.Reason != tc.reason || r.CompleteReferences || r.WriteAuthorized {
				t.Fatalf("receipt %+v", r)
			}
			if tc.reason == "" {
				if r.State != "observed_equal" || !slices.Equal(calls, []view{running, startup, running}) || r.Running == nil || r.Startup == nil {
					t.Fatalf("receipt=%+v calls=%v", r, calls)
				}
				if !r.Startup.Declared || r.Startup.Includes != 1 || r.Startup.Excludes != 1 || r.Startup.RouteMentions != 1 || r.Startup.OtherMentions != 1 {
					t.Fatalf("startup scope %+v", r.Startup)
				}
				raw, _ := json.Marshal(r)
				for _, x := range []string{"not-for-output", "www.example.org", "excluded.example.org", "pilot", "GigabitEthernet1"} {
					if strings.Contains(strings.ToLower(string(raw)), strings.ToLower(x)) {
						t.Fatalf("raw value leaked %s", x)
					}
				}
			} else if r.State != "hold" || r.Running != nil || r.Startup != nil {
				t.Fatalf("invalid pair leaked scope %+v", r)
			}
		})
	}
}

func TestReadOnlyIncompleteCoverageAndInput(t *testing.T) {
	noRefs := strings.ReplaceAll(config, " route object-group Pilot GigabitEthernet1 auto\n", "")
	noRefs = strings.ReplaceAll(noRefs, "opkg object-group fqdn PILOT enable\n", "")
	t.Run("success_without_global_authority", func(t *testing.T) {
		r := collect(context.Background(), "pilot", func(context.Context, view) ([]byte, error) { return []byte(noRefs), nil })
		if r.State != "observed_equal" || r.CompleteReferences || r.WriteAuthorized || r.Running == nil || r.Running.RouteMentions+r.Running.OtherMentions != 0 {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("equal_snapshots_cannot_prove_scope_absent", func(t *testing.T) {
		r := collect(context.Background(), "absent", func(context.Context, view) ([]byte, error) { return []byte(config), nil })
		if r.Reason != "scope_not_observed" || r.Running != nil || r.CompleteReferences || r.WriteAuthorized {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("validate_group_before_reads", func(t *testing.T) {
		r := collect(context.Background(), "pilot\nsystem configuration save", func(context.Context, view) ([]byte, error) { t.Fatal("unexpected read"); return nil, nil })
		if r.Reason != "invalid_scope" {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("startup_cannot_fallback", func(t *testing.T) {
		calls := []view{}
		r := collect(context.Background(), "Pilot", func(_ context.Context, v view) ([]byte, error) {
			calls = append(calls, v)
			if v == startup {
				return nil, errors.New("source refused secret details")
			}
			return []byte(config), nil
		})
		if !slices.Equal(calls, []view{running, startup}) || r.Reason != "startup_unavailable" || r.Running != nil {
			t.Fatalf("%+v %v", r, calls)
		}
	})
	t.Run("cancellation", func(t *testing.T) {
		c, cancel := context.WithCancel(context.Background())
		cancel()
		r := collect(c, "Pilot", func(context.Context, view) ([]byte, error) { t.Fatal("unexpected command"); return nil, nil })
		if r.Reason != "running_timeout" {
			t.Fatalf("%+v", r)
		}
	})
}

func TestReadOnlyNDMCProcessBoundary(t *testing.T) {
	makeReader := func(t *testing.T, body string) reader {
		t.Helper()
		p := filepath.Join(t.TempDir(), "fake-ndmc")
		if e := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0700); e != nil {
			t.Fatal(e)
		}
		return execReader(p)
	}
	t.Run("fixed_read_verbs", func(t *testing.T) {
		run := makeReader(t, "test \"$1\" = -c && test \"$#\" = 2 || exit 99\ncase \"$2\" in\n"+
			"'show running-config') printf running;;\n'more flash:startup-config') printf startup;;\n*) exit 98;;\nesac")
		for _, v := range []view{running, startup} {
			b, e := run(context.Background(), v)
			if e != nil || string(b) != string(v) {
				t.Fatalf("view=%s err=%v", v, e)
			}
		}
		if _, e := run(context.Background(), view("copy running-config startup-config")); e == nil {
			t.Fatal("unexpected command accepted")
		}
	})
	t.Run("collect_reads_independent_fixture_files", func(t *testing.T) {
		// Exact ndmc verbs read separate files; recording stderr is still disallowed.
		p := t.TempDir()
		runningPath := filepath.Join(p, "running")
		startupPath := filepath.Join(p, "startup")
		r := makeReader(t, "test \"$1\" = '-c' && test \"$#\" = '2' || exit 99\ncase \"$2\" in\n"+
			"'show running-config') cat '"+runningPath+"';;\n'more flash:startup-config') cat '"+startupPath+"';;\n*) exit 98;;\nesac")
		for _, path := range []string{runningPath, startupPath} {
			if e := os.WriteFile(path, []byte(config), 0600); e != nil {
				t.Fatal(e)
			}
		}
		if one := collect(context.Background(), "Pilot", r); one.State != "observed_equal" || one.CompleteReferences || one.WriteAuthorized {
			t.Fatalf("%+v", one)
		}
		onlySavedChanged := strings.Replace(config, "www.example.org", "other.example.org", 1)
		if e := os.WriteFile(startupPath, []byte(onlySavedChanged), 0600); e != nil {
			t.Fatal(e)
		}
		if two := collect(context.Background(), "Pilot", r); two.Reason != "running_startup_differ" || two.Running != nil {
			t.Fatalf("%+v", two)
		}
	})
	t.Run("stderr_is_not_evidence", func(t *testing.T) {
		run := makeReader(t, "printf 'warning with private material' >&2; printf 'incomplete data'")
		if b, e := run(context.Background(), running); e == nil || b != nil || strings.Contains(e.Error(), "private") {
			t.Fatalf("err=%v bytes=%d", e, len(b))
		}
	})
	t.Run("byte_limit", func(t *testing.T) {
		run := makeReader(t, "head -c 700000 /dev/zero")
		if b, e := run(context.Background(), running); !errors.Is(e, errLimit) || b != nil {
			t.Fatalf("err=%v bytes=%d", e, len(b))
		}
	})
	t.Run("parent_deadline", func(t *testing.T) {
		run := makeReader(t, "exec sleep 30")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		before := time.Now()
		if b, e := run(ctx, running); !errors.Is(e, context.DeadlineExceeded) || b != nil || time.Since(before) > time.Second {
			t.Fatalf("err=%v bytes=%d", e, len(b))
		}
	})
}

func TestNativeConfigurationPairRequiresIndependentStableFlash(t *testing.T) {
	for _, tc := range []struct {
		name, second, saved string
		ok                  bool
	}{
		{"stable", config, config, true},
		{"changed", strings.Replace(config, "www.example.org", "other.example.org", 1), config, false},
		{"unsaved", config, strings.Replace(config, "www.example.org", "other.example.org", 1), false},
		{"truncated", config, strings.TrimSuffix(config, "!\n"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			flash := 0
			got, err := nativeConfigurationPair(context.Background(), func() (string, error) {
				calls++
				if calls == 1 {
					return config, nil
				}
				return tc.second, nil
			}, func(_ context.Context, v view) ([]byte, error) {
				if v != startup {
					t.Fatal(v)
				}
				flash++
				return []byte(tc.saved), nil
			})
			if (err == nil) != tc.ok || flash != 1 || (tc.ok && (calls != 2 || got != config)) {
				t.Fatalf("err=%v calls=%d flash=%d", err, calls, flash)
			}
		})
	}
}
