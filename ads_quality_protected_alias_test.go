package main

import (
 "bufio"
 "fmt"
 "os"
 "strings"
 "testing"
 "github.com/miekg/dns"
 "vward/internal/dnsfilter"
)

func qualityAliasReply(t *testing.T, name,target string) *dns.Msg {
 t.Helper()
 q:=new(dns.Msg).SetQuestion(dns.Fqdn(name),dns.TypeA)
 r:=new(dns.Msg).SetReply(q)
 rr,e:=dns.NewRR(fmt.Sprintf("%s 60 IN CNAME %s",dns.Fqdn(name),dns.Fqdn(target)))
 if e!=nil {t.Fatal(e)}
 r.Answer=[]dns.RR{rr}
 return r
}

// Observation, not an asserted production contract: compare a direct
// protected query with the same target reached through an ordinary alias.
func TestADSQualityAuditProtectedAliasObservation(t *testing.T) {
 base,e:=dnsfilter.Parse(strings.NewReader("block suffix googleapis.com\nblock exact clientmetrics-pa.googleapis.com\nblock exact ads.lab.invalid\n"));if e!=nil {t.Fatal(e)}
 for _,target:=range []string{"play.googleapis.com","clientmetrics-pa.googleapis.com","ads.lab.invalid","ordinary.lab.invalid"} {
  const name="ordinary-alias.lab.invalid"
  direct:=adsBlockedWithCustom(base,nil,nil,target,nil)
  alias:=adsBlockedWithCustom(base,nil,nil,name,qualityAliasReply(t,name,target))
  t.Logf("AUDIT_PROTECTED_ALIAS synthetic_target=%s protected=%t direct_block=%t alias_block=%t",target,adsProtected(target),direct,alias)
 }
}

func TestADSQualityAuditProtectedAliasPinnedObservation(t *testing.T) {
 path:=os.Getenv("VWARD_ADS_BENCH_FIXTURE");if path=="" {t.Skip("pinned fixture opt-in")}
 base,n,e:=adsLoadPinned(path,adsBase);if e!=nil {t.Fatal(e)}
 removed:=base.ExcludeZone("hihonor.com","honor.com")
 f,e:=os.Open(path);if e!=nil {t.Fatal(e)};defer f.Close()
 seen:=map[string]bool{}
 checked,protectedNonTelemetry,mismatch:=0,0,0
 scanner:=bufio.NewScanner(f)
 for scanner.Scan() {
  d:=dnsfilter.NormalizeName(strings.TrimSpace(scanner.Text()))
  if d=="" || strings.HasPrefix(d,"#") || seen[d] {continue}
  seen[d]=true
  if !adsProtected(d) || adsKnownTelemetry(d) {continue}
  protectedNonTelemetry++
  const origin="ordinary-alias.lab.invalid"
  direct:=adsBlockedWithCustom(base,nil,nil,d,nil)
  alias:=adsBlockedWithCustom(base,nil,nil,origin,qualityAliasReply(t,origin,d))
  checked++
  if !direct&&alias {mismatch++;if mismatch<=10 {t.Logf("AUDIT_PINNED_PROTECTED_TARGET %s direct=allow alias=block",d)}}
 }
 if e=scanner.Err();e!=nil {t.Fatal(e)}
 t.Logf("AUDIT_PINNED_PROTECTED_ALIAS entries=%d vendor_removed=%d protected_nontelemetry_entries=%d checked=%d direct_allow_alias_block=%d",n,removed,protectedNonTelemetry,checked,mismatch)
 // Supplemental coverage delta is calculated on the pinned base, not
 // inferred from the nominal number of device rules. These are curated
 // rule targets and controls, not independent evidence of real ad traffic.
 targets:=[]string{"api.cid.samba.tv","events.cid.samba.tv","platform.cid.samba.tv","preferences.cid.samba.tv","acr0.samsungcloudsolution.com","aic.cdpbeacon.lgtvcommon.com","apm.yun.hihonor.com","apm-ap.yun.hihonor.com","apm-eu.yun.hihonor.com","apm-fr.yun.hihonor.com","apm-ru.yun.hihonor.com","apm-sg.yun.hihonor.com"}
 home:=t.TempDir()
 for _,label:=range []string{"BASE","TV","MOBILE","IOT"} {
  pr,ok:=adsProfileByKind(label);if !ok {t.Fatal(label)}
  extra,e:=adsExtraAt(pr,base,home);if e!=nil {t.Fatal(e)}
  directAdd,directAllow,aliasAdd,aliasAllow:=0,0,0,0
  for _,d:=range targets {
   const origin="ordinary-alias.lab.invalid"
   reply:=qualityAliasReply(t,origin,d)
   bD:=adsBlockedWithCustom(base,nil,nil,d,nil)
   pD:=adsBlockedWithCustom(base,extra,nil,d,nil)
   bA:=adsBlockedWithCustom(base,nil,nil,origin,reply)
   pA:=adsBlockedWithCustom(base,extra,nil,origin,reply)
   if pD&&!bD {directAdd++};if !pD&&bD {directAllow++}
   if pA&&!bA {aliasAdd++};if !pA&&bA {aliasAllow++}
   t.Logf("AUDIT_PINNED_PROFILE profile=%s target=%s direct_block=%t alias_block=%t",label,d,pD,pA)
  }
  t.Logf("AUDIT_PINNED_PROFILE_DELTA profile=%s targets=%d direct_added_block=%d direct_added_allow=%d alias_added_block=%d alias_added_allow=%d",label,len(targets),directAdd,directAllow,aliasAdd,aliasAllow)
 }
 // Count of potential mismatches, not actual observed aliases or device failures.
}
