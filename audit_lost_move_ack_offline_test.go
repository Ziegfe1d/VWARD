package main

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestOfflineAutoMoveLostAckCompensates(t *testing.T) {
	for _, kind := range []string{"lost-ack", "lost-read", "unreadable", "changed-policy"} {
		t.Run(kind, func(t *testing.T) {
			f := autoFixture()
			d := "www.youtube.com"
			src := f.groups["Auto_Domains"]
			target := f.groups["domain-list7"]
			src.Includes = []string{d, "unrelated.example.net"}
			failRead := 0
			call := func(ctx context.Context, s string) (string, error) {
				if s == "show running-config" && failRead > 0 {
					failRead--
					return "", fmt.Errorf("read failed")
				}
				r, e := f.command(ctx, s)
				if s == "no object-group fqdn Auto_Domains include "+d {
					target.Includes = without(target.Includes, d)
					switch kind {
					case "lost-ack":
						return "", fmt.Errorf("ack lost")
					case "lost-read":
						failRead = 1
					case "unreadable":
						failRead = 10
					case "changed-policy":
						target.RouteArgs = "ISP auto"
						target.Target = "ISP"
						return "", fmt.Errorf("ack lost")
					}
				}
				return r, e
			}
			_, e := applyAutoDomain(context.Background(), call, "Auto_Domains", "OpkgTun0", d, nil, time.Now(), func() bool { return true })
			if e == nil {
				t.Fatal("unconfirmed move succeeded")
			}
			restored := slices.Contains(src.Includes, d)
			if restored != (kind == "lost-ack" || kind == "lost-read") {
				t.Fatalf("restore=%v kind=%s commands=%v", restored, kind, f.commands)
			}
			if slices.Contains(f.commands, "system configuration save") {
				t.Fatal("failed transfer saved")
			}
		})
	}
}
