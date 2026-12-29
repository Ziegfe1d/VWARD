package main

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestAuditAutoMoveExternalDestLost(t *testing.T) {
	f := autoFixture()
	d := "www.youtube.com"
	f.groups["Auto_Domains"].Includes = []string{d, "keep.example.com"}
	call := func(ctx context.Context, s string) (string, error) {
		v, e := f.command(ctx, s)
		if s == "no object-group fqdn Auto_Domains include "+d {
			f.groups["domain-list7"].Includes = without(f.groups["domain-list7"].Includes, d)
		}
		return v, e
	}
	_, e := applyAutoDomain(context.Background(), call, "Auto_Domains", "OpkgTun0", d, nil, time.Now(), func() bool { return true })
	if e == nil {
		t.Fatal("false success")
	}
	if !hasEntry(f, "Auto_Domains", d) {
		t.Fatalf("source lost after destination concurrently removed: %v", f.commands)
	}
}

func TestAuditAutoMoveExternalPolicyChangedHold(t *testing.T) {
	for _, kind := range []string{"dest ISP", "source ISP", "exclude", "reference", "other edit", "permit revoked"} {
		t.Run(kind, func(t *testing.T) {
			f := autoFixture()
			d := "www.youtube.com"
			f.groups["Auto_Domains"].Includes = []string{d, "keep.example.com"}
			permit := true
			call := func(ctx context.Context, s string) (string, error) {
				v, e := f.command(ctx, s)
				if s == "no object-group fqdn Auto_Domains include "+d {
					f.groups["domain-list7"].Includes = without(f.groups["domain-list7"].Includes, d)
					switch kind {
					case "dest ISP":
						f.groups["domain-list7"].RouteArgs = "ISP auto"
						f.groups["domain-list7"].Target = "ISP"
					case "source ISP":
						f.groups["Auto_Domains"].RouteArgs = "ISP auto"
						f.groups["Auto_Domains"].Target = "ISP"
					case "exclude":
						f.groups["Auto_Domains"].Excludes = []string{"youtube.com"}
					case "reference":
						f.extra = "ip policy Custom\n    dns-proxy route object-group Auto_Domains ISP auto\n!\n"
					case "other edit":
						f.groups["Auto_Domains"].Includes = append(f.groups["Auto_Domains"].Includes, "other.example.org")
					case "permit revoked":
						permit = false
					}
				}
				return v, e
			}
			_, e := applyAutoDomain(context.Background(), call, "Auto_Domains", "OpkgTun0", d, nil, time.Now(), func() bool { return permit })
			if e == nil || slices.Contains(f.commands, "object-group fqdn Auto_Domains include "+d) || slices.Contains(f.commands, "system configuration save") {
				t.Fatal("unsafe compensation", f.commands, e)
			}
		})
	}
}
