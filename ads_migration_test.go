package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestADSMigrationPlanV1(t *testing.T) {
	const lan = "192.168.1.1"
	lines := legacyProfiles()
	own := adsOwnership{Schema: 1, Profiles: map[string][]string{}}
	for _, p := range adsProfiles {
		if adsExisting(adsReadState(lines), p) {
			own.Profiles[p.name] = adsProfileRows(lines, p.name)
		}
	}
	a := "filter assign host profile 00:11:22:33:44:55 VWARD_ADS_HONOR"
	b := "filter assign host profile 00:11:22:33:44:66 VWARD_ADS_TCL"
	lines = append(lines, a, b)
	own.Assignments = []string{a}
	p, e := planADSMigration(lines, lan, own, false)
	if e != nil || len(p.moves) != 1 || p.moves[0].new != "filter assign host profile 00:11:22:33:44:55 VWARD_ADS_MOBILE" || len(p.create) != 1 || p.create[0].label != "MOBILE" {
		t.Fatal(p, e)
	}
	if len(p.holds) == 0 || strings.Contains(strings.Join(p.holds, " "), "00:11") {
		t.Fatal("missing or private HOLD", p.holds)
	}
	p, e = planADSMigration(lines, lan, own, true)
	if e != nil || len(p.moves) != 0 || len(p.create) != 0 {
		t.Fatal(p, e)
	}
	p, e = planADSMigration(lines, lan, adsOwnership{}, false)
	if e != nil || len(p.moves) != 0 || len(p.create) != 0 || len(p.holds) == 0 {
		t.Fatal(p, e)
	}
}

func TestADSMigrationActualNative(t *testing.T) {
	for _, mode := range []string{"success", "start-fail", "create-fail", "assign-fail", "save-fail", "delete-fail", "foreign-reference", "check", "disabled", "foreign-assignment", "no-owned"} {
		t.Run(mode, func(t *testing.T) {
			raw := "!\nsystem\n!\ndns-proxy\n filter engine public\n"
			for _, p := range adsProfiles[:3] {
				raw += " filter profile " + p.name + " description VWARD ADS " + p.label + "\n"
				raw += fmt.Sprintf(" filter profile %s dns53 upstream 192.168.9.1:%d\n", p.name, p.port)
			}
			a := "filter assign host profile 00:11:22:33:44:55 VWARD_ADS_HONOR"
			b := "filter assign host profile 00:11:22:33:44:66 VWARD_ADS_TCL"
			raw += " " + a + "\n " + b + "\n!\n"
			if mode == "foreign-reference" {
				raw += "ip policy Test\n description VWARD_ADS_TCL\n!\n"
			}
			c, p, l := removalFixture(t, raw)
			// Extend actual ndmc process fixture with profile creation and assign
			// (native replacement, not deletion + addition).
			mock := strings.Replace(removalMock, "out=[];scope=\"\";drop=False", `if cmd.startswith("dns-proxy filter "):
 row=cmd[len("dns-proxy "):].replace('"',"")
 a=row.split()
 if a[1]=="profile" and len(a)==3:
  sys.exit(0)
 if a[1]=="assign":
  raw="\n".join(l for l in raw.splitlines() if not l.strip().startswith(" ".join(a[:5])+" "))+"\n"
 raw=raw.replace("dns-proxy\n","dns-proxy\n "+row+"\n")
 p.write_text(raw)
 if cmd==os.environ.get("RETIRE_FAIL"):sys.exit(9)
 print("confirmed");sys.exit(0)
out=[];scope="";drop=False`, 1)
			if mode == "save-fail" {
				mock = strings.Replace(mock, `saved.write_text(raw);print("Copied: running-config -> startup-config");sys.exit(0)`, `sys.exit(9)`, 1)
			}
			if e := os.WriteFile(c.NDMC, []byte(mock), 0700); e != nil {
				t.Fatal(e)
			}
			lines, _ := adsConfigLines(raw)
			own := adsOwnership{Schema: 1, Profiles: map[string][]string{}, Assignments: []string{a, b}}
			for _, pr := range adsProfiles[:3] {
				own.Profiles[pr.name] = adsProfileRows(lines, pr.name)
			}
			if mode == "foreign-assignment" {
				own.Assignments = []string{a}
			}
			if mode == "no-owned" {
				own = adsOwnership{Schema: 1, Profiles: map[string][]string{}}
			}
			if e := writeADSOwnership(own); e != nil {
				t.Fatal(e)
			}
			home := t.TempDir()
			if mode != "disabled" {
				os.WriteFile(filepath.Join(home, "enabled"), []byte("1"), 0600)
			}
			switch mode {
			case "create-fail":
				t.Setenv("RETIRE_FAIL", "dns-proxy filter profile VWARD_ADS_MOBILE description \"VWARD ADS MOBILE\"")
			case "assign-fail":
				t.Setenv("RETIRE_FAIL", "dns-proxy filter assign host profile 00:11:22:33:44:55 VWARD_ADS_MOBILE")
			case "delete-fail":
				t.Setenv("RETIRE_FAIL", "dns-proxy no filter profile VWARD_ADS_HONOR")
			}
			starts := 0
			start := func(_ configuration, ps []adsProfile) error {
				starts++
				if mode == "start-fail" {
					return errors.New("failed")
				}
				if len(ps) < 4 {
					t.Fatal(ps)
				}
				return nil
			}
			e := adsMigrationWith(c, mode != "check", home, start)
			out, _ := os.ReadFile(p)
			calls, _ := os.ReadFile(l)
			changed := string(out) != raw
			fail := strings.HasSuffix(mode, "-fail")
			if (e != nil) != fail {
				t.Fatal(e, mode, string(calls))
			}
			if mode == "disabled" || mode == "check" || mode == "no-owned" || mode == "start-fail" {
				if changed || strings.Contains(string(calls), "copy running-config") {
					t.Fatal("unexpected mutation", string(calls))
				}
				return
			}
			if fail {
				if _, pe := os.Stat(catalogPendingPath()); pe != nil {
					t.Fatal("pending not retained", pe)
				}
				if mode == "create-fail" || mode == "save-fail" {
					if !strings.Contains(string(out), a) || !strings.Contains(string(out), b) {
						t.Fatal("old assignment lost")
					}
				}
				if mode == "assign-fail" || mode == "delete-fail" {
					own, e := readADSOwnership()
					if e != nil || len(own.Profiles["VWARD_ADS_MOBILE"]) == 0 {
						t.Fatal("new listener receipt missing", e)
					}
				}
				return
			}
			if _, pe := os.Stat(catalogPendingPath()); !os.IsNotExist(pe) {
				t.Fatal(pe)
			}
			if !strings.Contains(string(out), "00:11:22:33:44:55 VWARD_ADS_MOBILE") || strings.Contains(string(out), "filter profile VWARD_ADS_HONOR ") {
				t.Fatal(string(out))
			}
			if mode == "success" && (!strings.Contains(string(out), "00:11:22:33:44:66 VWARD_ADS_TV") || strings.Contains(string(out), "filter profile VWARD_ADS_TCL ")) {
				t.Fatal(string(out))
			}
			if mode == "foreign-reference" && !strings.Contains(string(out), "description VWARD_ADS_TCL") {
				t.Fatal("reference lost")
			}
			if mode == "foreign-assignment" && !strings.Contains(string(out), b) {
				t.Fatal("foreign assignment lost")
			}
			if mode == "success" {
				before := starts
				if e := adsMigrationWith(c, true, home, start); e != nil || starts != before {
					t.Fatal("not idempotent", e)
				}
			}
		})
	}
}

func TestADSMigrationMergeAndHolds(t *testing.T) {
	const lan = "192.168.9.1"
	lines := []string{"filter engine public"}
	own := adsOwnership{Schema: 1, Profiles: map[string][]string{}}
	for _, p := range adsProfiles[:5] {
		lines = append(lines, "filter profile "+p.name+" description VWARD ADS "+p.label, fmt.Sprintf("filter profile %s dns53 upstream %s:%d", p.name, lan, p.port))
		own.Profiles[p.name] = adsProfileRows(lines, p.name)
	}
	plan, e := planADSMigration(lines, lan, own, false)
	if e != nil || len(plan.create) != 2 || len(plan.retire) != 4 || len(plan.moves) != 0 {
		t.Fatal(plan, e)
	}
	tv, _ := adsProfileByKind("tv")
	withTV := append(append([]string(nil), lines...), "filter profile "+tv.name+" description VWARD ADS TV", "filter profile "+tv.name+" dns53 upstream "+lan+":15358")
	own.Profiles[tv.name] = adsProfileRows(withTV, tv.name)
	plan, e = planADSMigration(withTV, lan, own, false)
	if e != nil || len(plan.create) != 1 || plan.create[0].label != "MOBILE" || len(plan.retire) != 4 {
		t.Fatal(plan, e)
	}
	foreign := append(append([]string(nil), lines...), "filter profile foreign dns53 upstream 127.0.0.1:15358")
	plan, e = planADSMigration(foreign, lan, own, false)
	if e != nil || len(plan.create) != 1 || len(plan.retire) != 1 || len(plan.holds) != 3 {
		t.Fatal(plan, e)
	}
	changed := append(append([]string(nil), lines...), "filter profile VWARD_ADS_TCL intercept enable")
	plan, e = planADSMigration(changed, lan, own, true)
	if e != nil || len(plan.retire) != 2 || len(plan.holds) != 2 {
		t.Fatal(plan, e)
	}
	entries := append(append([]string(nil), lines...), "filter assign host profile 00:11:22:33:44:55 VWARD_ADS_TCL", "filter assign host profile 00:11:22:33:44:55 VWARD_ADS_TCL")
	own.Assignments = []string{"filter assign host profile 00:11:22:33:44:55 VWARD_ADS_TCL"}
	plan, e = planADSMigration(entries, lan, own, false)
	if e != nil || len(plan.moves) != 0 || len(plan.holds) != 1 || len(plan.retire) != 3 {
		t.Fatal(plan, e)
	}
}

func TestADSMigrationRetirePortReference(t *testing.T) {
	p, _ := adsProfileByKind("honor")
	raw := "!\ndns-proxy\n filter profile VWARD_ADS_HONOR description VWARD ADS HONOR\n filter profile VWARD_ADS_HONOR dns53 upstream 192.168.9.1:15354\n!\n"
	ls, _ := adsConfigLines(raw)
	if !adsMigrationCanRetire(raw, ls, p) {
		t.Fatal("unreferenced source held")
	}
	for _, extra := range []string{"ip name-server 192.168.9.1:15354\n!\n", "ip policy A\n description VWARD_ADS_HONOR\n!\n"} {
		if adsMigrationCanRetire(raw+extra, ls, p) {
			t.Fatal("foreign dependency lost")
		}
	}
}
