package main

import (
	lc "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlifecycle"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"testing"
)

func TestNativeLifecycleSelectsExactForeignMember(t *testing.T) {
	s := lifecycleFixtureImage()
	r, p := nativeLifecycleRequest(s)
	if r.Op != "move" || r.Group != "LegacyYouTube" || r.Domain != "facebook.com" || p.State != "planned" {
		t.Fatalf("want exact move, got %+v %+v direct=%+v", r, p, lc.Preview(s, lc.Request{Op: "move", Group: "LegacyYouTube", Domain: "facebook.com"}))
	}
	s.Locks = map[string]bool{"LegacyYouTube": true}
	r, p = nativeLifecycleRequest(s)
	if r.Op == "move" {
		t.Fatalf("locked source selected: %+v %+v", r, p)
	}
}

func TestNativeLifecycleSaveAcknowledgement(t *testing.T) {
	cmd := "system configuration save"
	for _, tc := range []struct {
		got []rci.Result
		ok  bool
	}{
		{nil, false}, {[]rci.Result{{Command: cmd}}, false}, {[]rci.Result{{Command: cmd, Status: "error"}}, false}, {[]rci.Result{{Command: "unexpected", Status: "ok"}}, false}, {[]rci.Result{{Command: cmd, Status: "ok", Raw: []byte(`{"status":"ok"}`)}}, true},
		{[]rci.Result{{Command: cmd, Status: "message", Raw: []byte(`{"parse":{"status":[{"status":"message"}]}}`)}}, true},
		{[]rci.Result{{Command: cmd, Status: "message", Raw: []byte(`{"parse":{"status":[{"status":"message"},{"status":"warning"}]}}`)}}, false},
	} {
		if nativeLifecycleAck(tc.got, []string{cmd}) != tc.ok {
			t.Fatalf("receipt %+v", tc)
		}
	}
}
