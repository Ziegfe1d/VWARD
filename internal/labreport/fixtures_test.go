package labreport

import (
 "bytes"
 "crypto/sha256"
 "fmt"
 "testing"
)

func TestSharedDiagnosticFixture(t *testing.T) {
 r,err:=Diagnostic()
 if err!=nil {t.Fatal(err)}
 b,err:=r.JSON()
 if err!=nil {t.Fatal(err)}
 for _,marker:=range []string{`"tunnel_ipv4_conflict_free":{"state":"unknown","reason":"stale"`,`"ads_backend":{"state":"not_installed"`,`"domain_group_count":{"state":"known","count":0`} {
  if !bytes.Contains(b,[]byte(marker)){t.Fatal("lost typed distinction")}
 }
 envelope:=append([]byte(`{"version":"2.0.0","channel":"LAB","scope":"synthetic","release":false,"data":`),b...)
 envelope=append(envelope,[]byte("}\n")...)
 if fmt.Sprintf("%x",sha256.Sum256(envelope))!="26b171ba5e17ae9f37ec8fe5752a55fa81daf389bee135351b44699a5f86c1e7"{t.Fatal("diagnostic hash changed")}
}

func TestSharedEventFixture(t *testing.T) {
 e,err:=Events()
 if err!=nil{t.Fatal(err)}
 b,err:=e.JSON()
 if err!=nil{t.Fatal(err)}
 if !bytes.Contains(b,[]byte(`"state":"unknown","counts":null`)){t.Fatal("incomplete events not unknown")}
 envelope:=append([]byte(`{"version":"2.0.0","channel":"LAB","scope":"synthetic","release":false,"data":`),b...)
 envelope=append(envelope,[]byte("}\n")...)
 if fmt.Sprintf("%x",sha256.Sum256(envelope))!="60e058775a417dc524ad9503fedba2b01a83342ea914ba997f14898877e3a9c3"{t.Fatal("event hash changed")}
}
