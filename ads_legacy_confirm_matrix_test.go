package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestLegacyConfirmationMatrix(t *testing.T) {
	for _, mode := range []string{"only-honor", "both", "stale-config", "stale-ownership", "listener-ownership-change", "listener-custom-change", "unsaved-config", "wrong-token", "wrong-scope", "custom-rule", "foreign-reference", "modified-source", "foreign-target", "full", "no-assignment", "repeat", "intercept-both", "intercept-no-assignments", "intercept-timestamp", "intercept-timestamp-foreign-change", "intercept-timestamp-bad-save", "intercept-timestamp-checksum", "intercept-timestamp-checksum-auto", "intercept-timestamp-checksum-foreign-change", "intercept-missing-readback", "intercept-conflict-target"} {
		t.Run(mode, func(t *testing.T) {
			raw := "!\nsystem\n!\ndns-proxy\n filter engine public\n"
			for _, p := range adsProfiles[:3] {
				raw += " filter profile " + p.name + " description VWARD ADS " + p.label + "\n"
				raw += fmt.Sprintf(" filter profile %s dns53 upstream 192.168.9.1:%d\n", p.name, p.port)
			}
			a := "filter assign host profile 00:11:22:33:44:55 VWARD_ADS_HONOR"
			b := "filter assign host profile 00:11:22:33:44:66 VWARD_ADS_TCL"
			noAssignments := mode == "intercept-no-assignments" || strings.HasPrefix(mode, "intercept-timestamp")
			if mode != "no-assignment" && !noAssignments {
				raw += " " + a + "\n"
			}
			if !noAssignments {
				raw += " " + b + "\n"
			}
			outside := "object-group fqdn Unrelated\n include unrelated.example\n!\n"
			foreign := " filter profile Foreign description unrelated\n filter profile Foreign dns53 upstream 192.0.2.1:53\n filter assign host profile 00:11:22:33:44:77 Foreign\n"
			raw += foreign
			if strings.HasPrefix(mode, "intercept-") {
				raw += " filter profile VWARD_ADS intercept enable\n filter assign interface profile Home VWARD_ADS\n"
				raw = strings.ReplaceAll(raw, "description VWARD ADS HONOR", "description \"VWARD ADS HONOR\"")
				raw = strings.ReplaceAll(raw, "description VWARD ADS TCL", "description \"VWARD ADS TCL\"")
				raw = strings.Replace(raw, " filter profile VWARD_ADS_HONOR dns53 upstream 192.168.9.1:15354\n", " filter profile VWARD_ADS_HONOR dns53 upstream 192.168.9.1:15354\n filter profile VWARD_ADS_HONOR intercept enable\n", 1)
				raw = strings.Replace(raw, " filter profile VWARD_ADS_TCL dns53 upstream 192.168.9.1:15355\n", " filter profile VWARD_ADS_TCL dns53 upstream 192.168.9.1:15355\n filter profile VWARD_ADS_TCL intercept enable\n", 1)
				if mode == "intercept-conflict-target" {
					raw += " filter profile VWARD_ADS_MOBILE description VWARD ADS MOBILE\n filter profile VWARD_ADS_MOBILE dns53 upstream 192.168.9.1:15359\n"
				}
			}
			switch mode {
			case "modified-source":
				raw = strings.Replace(raw, "description VWARD ADS HONOR", "description Changed", 1)
			case "foreign-target":
				raw += " filter profile VWARD_ADS_MOBILE description VWARD ADS MOBILE\n filter profile VWARD_ADS_MOBILE dns53 upstream 192.168.9.1:15359\n"
			case "full":
				for j := 0; j < 4; j++ {
					raw += fmt.Sprintf(" filter profile Foreign%d description unrelated\n", j)
				}
			}
			raw += "!\n" + outside
			if mode == "foreign-reference" {
				raw += "ip policy Unrelated\n description VWARD_ADS_HONOR\n!\n"
			}
			if strings.HasPrefix(mode, "intercept-timestamp") {
				raw = "! $$$ Last change: Thu, 31 Dec 2026 03:40:40 GMT\n" + raw
			}
			if strings.Contains(mode, "checksum") {
				raw = "! $$$ Agent: default\n! $$$ Md5 checksum: 0123456789abcdef0123456789abcdef\n! $$$ Model: Viva\n! $$$ Username: admin\n! $$$ Version: 5.02.C.2.0-1\n" + raw
			}
			c, p, l := removalFixture(t, raw)
			mock := strings.Replace(removalMock, "out=[];scope=\"\";drop=False", `if cmd.startswith("dns-proxy filter "):
 row=cmd[len("dns-proxy "):].replace('"',"")
 a=row.split()
 if a[1]=="profile" and len(a)==3:
  sys.exit(0)
 if a[1]=="assign":
  raw="\n".join(l for l in raw.splitlines() if not l.strip().startswith(" ".join(a[:5])+" "))+"\n"
 raw=raw.replace("dns-proxy\n","dns-proxy\n "+row+"\n")
 p.write_text(raw)
 print("confirmed");sys.exit(0)
out=[];scope="";drop=False`, 1)
			if strings.HasPrefix(mode, "intercept-timestamp") {
				ack := `Core::FileSystem::Repository: Copied "flash:startup-config".`
				if mode == "intercept-timestamp-bad-save" {
					ack += " unexpected"
				}
				mock = strings.Replace(mock, `print("Copied: running-config -> startup-config")`, "print("+fmt.Sprintf("%q", ack)+")", 1)
				mock = strings.Replace(mock, "p.write_text(raw)\n print", `raw=raw.replace("03:40:40 GMT","03:40:44 GMT").replace("03:40:44 GMT","03:40:45 GMT")
 if cmd.endswith("intercept enable") and os.environ.get("TEST_ADS_FOREIGN")=="1":raw=raw.replace("include unrelated.example","include changed.example")
 p.write_text(raw)
 print`, 1)
				mock = strings.Replace(mock, "p.write_text(written)", `written=written.replace("03:40:45 GMT","03:40:46 GMT")
p.write_text(written)`, 1)
				if mode == "intercept-timestamp-foreign-change" || mode == "intercept-timestamp-checksum-foreign-change" {
					t.Setenv("TEST_ADS_FOREIGN", "1")
				} else {
					t.Setenv("TEST_ADS_FOREIGN", "")
				}
			}
			if mode == "intercept-missing-readback" {
				mock = strings.Replace(mock, "a=row.split()", "a=row.split()\n if a[1]==\"profile\" and len(a)==5 and a[3]==\"intercept\":sys.exit(0)", 1)
			}
			if strings.Contains(mode, "checksum") {
				mock = strings.Replace(mock, "p.write_text(raw)\n print", `raw=raw.replace("0123456789abcdef0123456789abcdef","1123456789abcdef0123456789abcdef")
 p.write_text(raw)
 print`, 1)
				mock = strings.Replace(mock, "p.write_text(written)", `written=written.replace("1123456789abcdef0123456789abcdef","2123456789abcdef0123456789abcdef")
p.write_text(written)`, 1)
			}
			if e := os.WriteFile(c.NDMC, []byte(mock), 0700); e != nil {
				t.Fatal(e)
			}
			home := t.TempDir()
			if e := os.WriteFile(filepath.Join(home, "enabled"), []byte("1"), 0600); e != nil {
				t.Fatal(e)
			}
			if mode == "custom-rule" {
				if e := os.WriteFile(filepath.Join(home, "honor.rules"), []byte("example.test\n"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			labels := []string{"HONOR"}
			if mode == "both" || mode == "repeat" || mode == "intercept-both" || noAssignments || mode == "intercept-missing-readback" {
				labels = append(labels, "TCL")
			}
			starts := 0
			start := func(_ configuration, ps []adsProfile) error {
				starts++
				if mode == "listener-ownership-change" {
					return writeADSOwnership(adsOwnership{Schema: 1, Engine: true, Profiles: map[string][]string{}})
				}
				if mode == "listener-custom-change" {
					return os.WriteFile(filepath.Join(home, "honor.rules"), []byte("example.test\n"), 0600)
				}
				return nil
			}
			if mode == "intercept-timestamp-checksum-auto" {
				lines, e := adsConfigLines(raw)
				if e != nil {
					t.Fatal(e)
				}
				ownership := adsOwnership{Schema: 1, Profiles: map[string][]string{}}
				for _, name := range []string{"VWARD_ADS_HONOR", "VWARD_ADS_TCL"} {
					ownership.Profiles[name] = adsProfileRows(lines, name)
				}
				if e = writeADSOwnership(ownership); e != nil {
					t.Fatal(e)
				}
				if e = adsMigrationWith(c, true, home, start); e != nil {
					t.Fatal(e)
				}
				result, e := os.ReadFile(p)
				if e != nil {
					t.Fatal(e)
				}
				state, e := adsConfigLines(string(result))
				if e != nil {
					t.Fatal(e)
				}
				st := adsReadState(state)
				own, e := readADSOwnership()
				if e != nil {
					t.Fatal(e)
				}
				for _, kind := range []string{"mobile", "tv"} {
					dest, _ := adsProfileByKind(kind)
					if !adsMigrationExact(state, st, dest, c.RouterDNS, own) || !st.profiles[dest.name].interceptEnabled {
						t.Fatal("missing destination", kind)
					}
				}
				for _, kind := range []string{"honor", "tcl"} {
					old, _ := adsProfileByKind(kind)
					if adsExisting(st, old) {
						t.Fatal("legacy retained", kind)
					}
				}
				saved, _ := os.ReadFile(os.Getenv("RETIRE_SAVED"))
				if string(saved) != string(result) {
					t.Fatal("save mismatch")
				}
				if _, e = os.Stat(catalogPendingPath()); !os.IsNotExist(e) {
					t.Fatal("pending remains", e)
				}
				if !strings.Contains(string(result), outside) || !strings.Contains(string(result), foreign) {
					t.Fatal("foreign settings lost")
				}
				before := starts
				if e = adsMigrationWith(c, true, home, start); e != nil || starts != before {
					t.Fatal("repeat changed state", e)
				}
				return
			}
			preview := func() (string, error) {
				f, e := os.CreateTemp(t.TempDir(), "stdout")
				if e != nil {
					t.Fatal(e)
				}
				old := os.Stdout
				os.Stdout = f
				e = adsMigrationLegacyWith(c, false, home, start, labels, "")
				os.Stdout = old
				f.Seek(0, 0)
				b, _ := io.ReadAll(f)
				f.Close()
				return string(b), e
			}
			out, e := preview()
			current, _ := os.ReadFile(p)
			calls, _ := os.ReadFile(l)
			if string(current) != raw || starts != 0 || strings.Contains(string(calls), "copy running-config") {
				t.Fatal("preview mutated configuration", out, e)
			}
			if _, e := os.Stat(adsOwnershipPath()); !os.IsNotExist(e) {
				t.Fatal("preview created receipt", e)
			}
			tokenMatch := regexp.MustCompile(`Токен:\s*([0-9a-f]{64})`).FindStringSubmatch(out)
			hold := mode == "intercept-conflict-target" || mode == "custom-rule" || mode == "foreign-reference" || mode == "modified-source" || mode == "foreign-target" || mode == "full"
			if hold && len(tokenMatch) == 0 {
				return
			}
			if e != nil || len(tokenMatch) != 2 {
				t.Fatal("missing token", out, e)
			}
			token := tokenMatch[1]
			if mode == "wrong-token" {
				token = strings.Repeat("0", 64)
			}
			applyLabels := labels
			if mode == "wrong-scope" {
				applyLabels = []string{"HONOR", "TCL"}
			}
			if mode == "stale-config" {
				raw += "system\n description changed\n!\n"
				os.WriteFile(p, []byte(raw), 0600)
			}
			if mode == "stale-ownership" {
				own := adsOwnership{Schema: 1, Engine: true, Profiles: map[string][]string{}}
				if e := writeADSOwnership(own); e != nil {
					t.Fatal(e)
				}
			}
			if mode == "unsaved-config" {
				os.WriteFile(os.Getenv("RETIRE_SAVED"), []byte(raw+"system\n description changed\n!\n"), 0600)
			}
			oldOwn, oldOwnErr := os.ReadFile(adsOwnershipPath())
			oldSaved, _ := os.ReadFile(os.Getenv("RETIRE_SAVED"))
			oldCalls, _ := os.ReadFile(l)
			e = adsMigrationLegacyWith(c, true, home, start, applyLabels, token)
			current, _ = os.ReadFile(p)
			got := string(current)
			if mode == "listener-ownership-change" || mode == "listener-custom-change" {
				ownNow, ownErr := readADSOwnership()
				savedNow, _ := os.ReadFile(os.Getenv("RETIRE_SAVED"))
				callsNow, _ := os.ReadFile(l)
				delta := string(callsNow[len(oldCalls):])
				if e == nil || got != raw || starts != 1 || ownErr != nil || len(ownNow.Profiles) != 0 || string(savedNow) != string(oldSaved) || strings.Contains(delta, "dns-proxy filter ") || strings.Contains(delta, "copy running-config") {
					t.Fatal("change during start unsafe", e, delta)
				}
				return
			}
			noChange := hold || mode == "wrong-token" || mode == "wrong-scope" || mode == "stale-config" || mode == "stale-ownership" || mode == "unsaved-config"
			if noChange {
				newOwn, newOwnErr := os.ReadFile(adsOwnershipPath())
				newSaved, _ := os.ReadFile(os.Getenv("RETIRE_SAVED"))
				newCalls, _ := os.ReadFile(l)
				delta := string(newCalls[len(oldCalls):])
				if got != raw || starts != 0 || string(newOwn) != string(oldOwn) || (newOwnErr == nil) != (oldOwnErr == nil) || string(newSaved) != string(oldSaved) || strings.Contains(delta, "dns-proxy filter ") || strings.Contains(delta, "copy running-config") {
					t.Fatal("unsafe mutation", mode, e, got, delta)
				}
				return
			}
			if mode == "intercept-timestamp-bad-save" {
				if e == nil || !strings.Contains(got, "filter profile VWARD_ADS_HONOR ") || !strings.Contains(got, "filter profile VWARD_ADS_TCL ") {
					t.Fatal("unconfirmed save accepted", e, got)
				}
				if _, err := os.Stat(catalogPendingPath()); err != nil {
					t.Fatal("pending absent", err)
				}
				return
			}
			if mode == "intercept-timestamp-foreign-change" || mode == "intercept-timestamp-checksum-foreign-change" {
				if e == nil || !strings.Contains(got, "include changed.example") || !strings.Contains(got, "filter profile VWARD_ADS_HONOR ") || !strings.Contains(got, "filter profile VWARD_ADS_TCL ") {
					t.Fatal("actual foreign change accepted", e, got)
				}
				if _, err := os.Stat(catalogPendingPath()); err != nil {
					t.Fatal("pending absent", err)
				}
				return
			}
			if mode == "intercept-missing-readback" {
				if e == nil || !strings.Contains(got, a) || !strings.Contains(got, b) {
					t.Fatal("missing intercept readback must retain assignments", e, got)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			if mode == "intercept-both" || noAssignments {
				if !strings.Contains(got, "filter assign interface profile Home VWARD_ADS") {
					t.Fatal("base assignment lost")
				}
				for _, n := range []string{"VWARD_ADS", "VWARD_ADS_MOBILE", "VWARD_ADS_TV"} {
					if !strings.Contains(got, "filter profile "+n+" intercept enable") {
						t.Fatal("intercept lost", n, got)
					}
				}
			}
			stored, _ := os.ReadFile(os.Getenv("RETIRE_SAVED"))
			if string(stored) != got {
				t.Fatal("saved configuration mismatch")
			}
			if !strings.Contains(got, outside) || !strings.Contains(got, foreign) {
				t.Fatal("foreign configuration lost", got)
			}
			if strings.Contains(got, "filter profile VWARD_ADS_HONOR ") {
				t.Fatal("legacy profile retained", got)
			}
			if mode != "no-assignment" && !noAssignments && !strings.Contains(got, "00:11:22:33:44:55 VWARD_ADS_MOBILE") {
				t.Fatal("assignment not migrated", got)
			}
			if mode == "both" || mode == "repeat" || mode == "intercept-both" || noAssignments || mode == "intercept-missing-readback" {
				if (!noAssignments && !strings.Contains(got, "00:11:22:33:44:66 VWARD_ADS_TV")) || strings.Contains(got, "filter profile VWARD_ADS_TCL ") {
					t.Fatal("TV migration failed", got)
				}
			} else if !strings.Contains(got, b) {
				t.Fatal("unapproved scope modified", got)
			}
			if mode == "repeat" {
				before := starts
				oldCalls, _ := os.ReadFile(l)
				for i := 0; i < 2; i++ {
					e = adsMigrationLegacyWith(c, true, home, start, applyLabels, token)
					if e == nil {
						t.Fatal("replay allowed")
					}
					if e = adsMigrationWith(c, true, home, start); e != nil {
						t.Fatal(e)
					}
				}
				again, _ := os.ReadFile(p)
				newCalls, _ := os.ReadFile(l)
				delta := string(newCalls[len(oldCalls):])
				if string(again) != got || starts != before || strings.Contains(delta, "copy running-config") || strings.Contains(delta, "dns-proxy filter ") {
					t.Fatal("replay/ordinary repeat mutated", delta)
				}
			}
		})
	}
}
