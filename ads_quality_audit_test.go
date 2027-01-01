package main

import (
 "fmt"
 "os"
 "path/filepath"
 "strings"
 "testing"

 "github.com/miekg/dns"
 "vward/internal/dnsfilter"
)

// Independently chosen synthetic truth labels. No live DNS or private traffic.
// This asserts policy decisions, not actual advertising inventory or device compatibility.
func TestADSQualityAuditSyntheticMatrix(t *testing.T) {
 parse := func(raw string) *dnsfilter.Policy {
  t.Helper()
  p,e := dnsfilter.Parse(strings.NewReader(raw))
  if e!=nil { t.Fatal(e) }; return p
 }
 base:=parse("block suffix ads.lab.invalid\nblock exact metrics.lab.invalid\nblock exact allowed.lab.invalid\nblock suffix googleapis.com\n")
 local:=parse("allow exact allowed.lab.invalid\nblock exact custom-ad.lab.invalid\n")
 home:=t.TempDir()
 if e:=os.WriteFile(filepath.Join(home,"iot.rules"),[]byte("block exact iot-ad.lab.invalid\n"),0600);e!=nil {t.Fatal(e)}
 for _, profileName:=range []string{"BASE","TV","MOBILE","IOT"} {
  profile,ok:=adsProfileByKind(profileName);if !ok {t.Fatal(profileName)}
  extra,e:=adsExtraAt(profile,base,home);if e!=nil {t.Fatal(e)}
  tv,mobile,iot:=profileName=="TV",profileName=="MOBILE",profileName=="IOT"
  cases:=[]struct{name,alias string; want bool}{
   {"ads.lab.invalid","",true},
   {"sub.ads.lab.invalid","",true},
   {"notads.lab.invalid","",false},
   {"ads.lab.invalid.lookalike.invalid","",false},
   {"METRICS.LAB.INVALID.","",true},
   {"child.metrics.lab.invalid","",false},
   {"allowed.lab.invalid","",false},
   {"custom-ad.lab.invalid","",true},
   {"ordinary.lab.invalid","",false},
   {"play.googleapis.com","",false},
   {"clientmetrics-pa.googleapis.com","",true},
   {"api.cid.samba.tv","",tv},
   {"child.api.cid.samba.tv","",false},
   {"acr0.samsungcloudsolution.com","",false},
   {"apm.yun.hihonor.com","",mobile},
   {"child.apm.yun.hihonor.com","",false},
   {"account.hihonor.com","",false},
   {"iot-ad.lab.invalid","",iot},
   {"child.iot-ad.lab.invalid","",false},
   {"direct-alias.lab.invalid","ads.lab.invalid",true},
   {"suffix-alias.lab.invalid","sub.ads.lab.invalid",true},
   {"allowed-alias.lab.invalid","allowed.lab.invalid",false},
   {"custom-alias.lab.invalid","custom-ad.lab.invalid",true},
   {"safe-alias.lab.invalid","ordinary.lab.invalid",false},
   {"tv-alias.lab.invalid","api.cid.samba.tv",tv},
   {"mobile-alias.lab.invalid","apm.yun.hihonor.com",mobile},
   {"iot-alias.lab.invalid","iot-ad.lab.invalid",iot},
   {"allowed.lab.invalid","ads.lab.invalid",false},
   {"play.googleapis.com","ads.lab.invalid",false},
  }
  for _,kind:=range []string{"direct","alias"} {
   tp,tn,fp,fn:=0,0,0,0
   for _,tc:=range cases {
    if (tc.alias=="")!=(kind=="direct") {continue}
    var response *dns.Msg
    if tc.alias!="" {
     q:=new(dns.Msg).SetQuestion(dns.Fqdn(tc.name),dns.TypeA)
     response=new(dns.Msg).SetReply(q)
     rr,e:=dns.NewRR(fmt.Sprintf("%s 60 IN CNAME %s",dns.Fqdn(tc.name),dns.Fqdn(tc.alias)));if e!=nil {t.Fatal(e)}
     response.Answer=[]dns.RR{rr}
    }
    got:=adsBlockedWithCustom(base,extra,local,tc.name,response)
    switch {case got&&tc.want:tp++;case !got&&!tc.want:tn++;case got:fp++;default:fn++}
    if got!=tc.want {t.Errorf("%s %s name=%s alias=%s got=%v want=%v",profileName,kind,tc.name,tc.alias,got,tc.want)}
   }
   t.Logf("AUDIT_SYNTHETIC profile=%s kind=%s TP=%d TN=%d FP=%d FN=%d",profileName,kind,tp,tn,fp,fn)
  }
 }
}
