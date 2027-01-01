package diagnostic

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

func sample() Snapshot {
	return Snapshot{
		AsOf: 1000, Version: Version{Known: true, Major: 2}, Mode: ModeAll,
		Model: VivaKN1913, Arch: MIPSLE,
		Memory: Memory{Known: true, At: 900, TotalKiB: 262144, AvailableKiB: 65536},
		VPNBackend: Observation{Value: Positive, At: 900, Reason: Observed},
		TunnelIPv4ConflictFree: Observation{Value: Negative, At: 900, Reason: Observed},
		ADSBackend: Observation{Value: Disabled, At: 900, Reason: DisabledReason},
		ADSPending: Observation{Value: Negative, At: 900, Reason: Observed},
		DomainPending: Observation{Value: Positive, At: 900, Reason: Observed},
		IPPending: Observation{Value: Unknown, Reason: Timeout},
		ADSProfiles: Metric{Known: true, At: 900, Count: 3},
		ADSAssignments: Metric{Known: true, At: 900},
		DomainGroupCount: Metric{Known: true, At: 900, Count: 4},
		IPOwnedCount: Metric{Known: true, At: 900},
	}
}

func render(t testing.TB, s Snapshot) []byte {
	t.Helper()
	r, err := Build(s)
	if err != nil { t.Fatal(err) }
	b, err := r.JSON()
	if err != nil { t.Fatal(err) }
	return b
}
func has(t *testing.T, b []byte, v string) {
	t.Helper()
	if !bytes.Contains(b, []byte(v)) { t.Errorf("missing %s in %s", v, b) }
}

func TestBuildModes(t *testing.T) {
	for _, tc := range []struct{ mode Mode; vpn, ads, label string }{
		{ModeAll, "unknown", "unknown", "all"},
		{ModeVPN, "unknown", "not_installed", "vpn"},
		{ModeADS, "not_installed", "unknown", "ads"},
		{ModeUnknown, "unknown", "unknown", "unknown"},
	} {
		b := render(t, Snapshot{AsOf: 1, Mode: tc.mode})
		has(t,b,`"mode":"`+tc.label+`"`)
		has(t,b,`"vpn_backend":{"state":"`+tc.vpn+`"`)
		has(t,b,`"ads_backend":{"state":"`+tc.ads+`"`)
	}
	has(t,render(t,sample()),`"ads_backend":{"state":"disabled","reason":"disabled","age":"fresh"}`)
}

func TestBuildUnknownAndFreshness(t *testing.T) {
	for _,tc := range []struct{ obs Observation; state,reason,age string }{
		{Observation{}, "unknown","not_observed","unknown"},
		{Observation{Reason:Unavailable}, "unknown","unavailable","unknown"},
		{Observation{Reason:Timeout, At:700}, "unknown","timeout","fresh"},
		{Observation{Value:Negative, Reason:Observed, At:700}, "negative","observed","fresh"},
		{Observation{Value:Positive, Reason:Observed, At:699}, "unknown","stale","stale"},
		{Observation{Reason:Unavailable, At:699}, "unknown","stale","stale"},
	} {
		s:=sample(); s.VPNBackend=tc.obs
		has(t,render(t,s),`"vpn_backend":{"state":"`+tc.state+`","reason":"`+tc.reason+`","age":"`+tc.age+`"}`)
	}
	s:=sample()
	has(t,render(t,s),`"ads_assignments":{"state":"known","count":0,"reason":"observed","age":"fresh"}`)
	s.ADSAssignments=Metric{}
	has(t,render(t,s),`"ads_assignments":{"state":"unknown","count":0,"reason":"not_observed","age":"unknown"}`)
	s.ADSAssignments=Metric{Known:true,At:699,Count:12}
	has(t,render(t,s),`"ads_assignments":{"state":"unknown","count":0,"reason":"stale","age":"stale"}`)
	s.Memory.At=699
	has(t,render(t,s),`"memory":{"state":"unknown","total_kib":0,"available_kib":0,"swap_total_kib":0,"reason":"stale","age":"stale"}`)
}

func TestBuildRejectsContradictionsAndBounds(t *testing.T) {
	for name, mutate := range map[string]func(*Snapshot){
		"zero asof":func(s *Snapshot){s.AsOf=0},
		"version payload":func(s *Snapshot){s.Version.Known=false},
		"version cap":func(s *Snapshot){s.Version.Patch=1000},
		"mode":func(s *Snapshot){s.Mode=Mode(255)},
		"model":func(s *Snapshot){s.Model=Model(255)},
		"arch":func(s *Snapshot){s.Arch=Arch(255)},
		"future":func(s *Snapshot){s.VPNBackend.At=1001},
		"no observed time":func(s *Snapshot){s.VPNBackend.At=0},
		"invalid reason":func(s *Snapshot){s.VPNBackend.Reason=Reason(255)},
		"invalid state":func(s *Snapshot){s.VPNBackend.Value=State(255)},
		"not installed input":func(s *Snapshot){s.VPNBackend.Reason=NotInstalled},
		"negative timeout":func(s *Snapshot){s.VPNBackend.Value=Negative;s.VPNBackend.Reason=Timeout},
		"unknown observed":func(s *Snapshot){s.VPNBackend.Value=Unknown},
		"disabled observed":func(s *Snapshot){s.VPNBackend.Value=Disabled},
		"absent vpn":func(s *Snapshot){s.Mode=ModeADS},
		"absent ads":func(s *Snapshot){s.Mode=ModeVPN},
		"memory unknown data":func(s *Snapshot){s.Memory.Known=false},
		"memory impossible":func(s *Snapshot){s.Memory.AvailableKiB=s.Memory.TotalKiB+1},
		"memory cap":func(s *Snapshot){s.Memory.SwapTotalKiB=16777217},
		"memory future":func(s *Snapshot){s.Memory.At=1001},
		"metric unknown data":func(s *Snapshot){s.ADSProfiles.Known=false},
		"metric missing time":func(s *Snapshot){s.ADSProfiles.At=0},
		"metric future":func(s *Snapshot){s.ADSProfiles.At=1001},
		"profiles cap":func(s *Snapshot){s.ADSProfiles.Count=9},
		"counts cap":func(s *Snapshot){s.IPOwnedCount.Count=1000001},
	}{
		t.Run(name,func(t *testing.T){s:=sample();mutate(&s);r,err:=Build(s);if !errors.Is(err,ErrHold){t.Fatalf("expected HOLD, got %v",err)};if _,err=r.JSON();!errors.Is(err,ErrHold){t.Fatal("invalid report rendered")}})
	}
	s:=sample();s.ADSProfiles.Count=8;s.IPOwnedCount.Count=1000000;s.Memory.TotalKiB=16777216;s.Version.Patch=999
	render(t,s)
}

func TestReportSemanticLimits(t *testing.T) {
	s:=sample()
	b:=render(t,s)
	has(t,b,`"scope":"synthetic"`)
	has(t,b,`"vpn_backend":{"state":"positive"`)
	has(t,b,`"tunnel_ipv4_conflict_free":{"state":"negative"`)
	has(t,b,`"domain_pending":{"state":"positive"`)
	has(t,b,`"ip_owned_count":{"state":"known","count":0`)
	for _,bad:=range []string{"client_connected","client_path","foreign_routes_absent","change_completed","probe_success"}{
		if bytes.Contains(b,[]byte(bad)){ t.Errorf("unjustified assertion %s",bad) }
	}
	s.Mode=ModeUnknown
	has(t, render(t,s), `"vpn_backend":{"state":"unknown"`)
}

func TestJSONDeterministicAndBounded(t *testing.T) {
	const golden = `{"schema":1,"scope":"synthetic","version":{"state":"known","major":2,"minor":0,"patch":0},"mode":"all","model":"viva_kn1913","arch":"mipsle","memory":{"state":"known","total_kib":262144,"available_kib":65536,"swap_total_kib":0,"reason":"observed","age":"fresh"},"vpn_backend":{"state":"positive","reason":"observed","age":"fresh"},"tunnel_ipv4_conflict_free":{"state":"negative","reason":"observed","age":"fresh"},"ads_backend":{"state":"disabled","reason":"disabled","age":"fresh"},"ads_pending":{"state":"negative","reason":"observed","age":"fresh"},"domain_pending":{"state":"positive","reason":"observed","age":"fresh"},"ip_pending":{"state":"unknown","reason":"timeout","age":"unknown"},"ads_profiles":{"state":"known","count":3,"reason":"observed","age":"fresh"},"ads_assignments":{"state":"known","count":0,"reason":"observed","age":"fresh"},"domain_group_count":{"state":"known","count":4,"reason":"observed","age":"fresh"},"ip_owned_count":{"state":"known","count":0,"reason":"observed","age":"fresh"}}`
	r,err:=Build(sample());if err!=nil {t.Fatal(err)}
	b,err:=r.JSON();if err!=nil {t.Fatal(err)}
	if string(b)!=golden||len(b)>8192 {t.Fatalf("unexpected JSON: %s",b)}
	b[0]='X'
	b2,err:=r.JSON();if err!=nil||string(b2)!=golden{t.Fatal("not independent")}
	if _,err=(Report{}).JSON();!errors.Is(err,ErrHold){t.Fatal("zero report must HOLD")}
}

func TestReportAllowlist(t *testing.T) {
	b:=render(t,sample())
	var m map[string]json.RawMessage
	if err:=json.Unmarshal(b,&m);err!=nil{t.Fatal(err)}
	keys:=strings.Fields("schema scope version mode model arch memory vpn_backend tunnel_ipv4_conflict_free ads_backend ads_pending domain_pending ip_pending ads_profiles ads_assignments domain_group_count ip_owned_count")
	if len(m)!=len(keys){t.Fatal("wrong key count")}
	for _,k:=range keys{if _,ok:=m[k];!ok{t.Errorf("missing key %s",k)}}
	for _,k:=range []string{"vpn_backend","tunnel_ipv4_conflict_free","ads_backend","ads_pending","domain_pending","ip_pending"}{
		var o map[string]string
		if err:=json.Unmarshal(m[k],&o);err!=nil||len(o)!=3{t.Fatal("unexpected observation keys")}
		if !strings.Contains("|unknown|positive|negative|disabled|not_installed|","|"+o["state"]+"|")||!strings.Contains("|not_observed|unavailable|timeout|observed|stale|not_installed|disabled|","|"+o["reason"]+"|")||!strings.Contains("|unknown|fresh|stale|","|"+o["age"]+"|"){t.Fatal("unexpected vocabulary")}
	}
	for _,key:=range []string{`"as_of"`,`"at"`,`"timestamp"`}{if bytes.Contains(b,[]byte(key)){t.Errorf("timestamp key %s",key)}}
}

func TestBuildConcurrentReadOnly(t *testing.T) {
	s:=sample(); want:=render(t,s)
	var wg sync.WaitGroup
	for i:=0;i<32;i++{wg.Add(1);go func(){defer wg.Done();r,err:=Build(s);if err!=nil{t.Error(err);return};b,err:=r.JSON();if err!=nil||!bytes.Equal(b,want){t.Error("non-deterministic concurrent build")}}()}
	wg.Wait()
}

func BenchmarkBuildReport(b *testing.B) {
	s:=sample();b.ReportAllocs()
	for i:=0;i<b.N;i++{if _,err:=Build(s);err!=nil{b.Fatal(err)}}
}
func BenchmarkRenderReport(b *testing.B) {
	r,err:=Build(sample());if err!=nil{b.Fatal(err)};b.ReportAllocs()
	for i:=0;i<b.N;i++{if _,err:=r.JSON();err!=nil{b.Fatal(err)}}
}
