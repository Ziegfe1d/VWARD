package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestADSFilterCatalogAndLegacySelection(t *testing.T) {
	home := t.TempDir()
	old, err := adsSelectedListAt(home)
	if err != nil || old != adsBase {
		t.Fatalf("legacy default got %+v err=%v", old, err)
	}
	for _, name := range []string{"pro", "normal", "oisd-small"} {
		l, ok := adsListByName(name)
		digest, verified := adsListDigest(l)
		if !ok || !verified || len(digest) != 64 || l.Max != adsBase.Max || l.Min != adsBase.Min {
			t.Fatalf("invalid catalog entry %q: %+v checksum=%s", name, l, digest)
		}
		if err = adsWriteFilter(home, l); err != nil { t.Fatal(err) }
		got, err := adsSelectedListAt(home)
		if err != nil || got != l { t.Fatalf("readback %q: %+v %v", name,got,err) }
	}
	for _, name := range []string{"", "../pro", "https://example.invalid", "PRO", "pro normal"} {
		if _,ok:=adsListByName(name);ok{t.Fatalf("arbitrary selector accepted %q",name)}
	}
	l := adsBase
	l.URL = "https://example.invalid"
	if _,ok:=adsListDigest(l);ok{t.Fatal("unapproved URL accepted")}
	path := filepath.Join(home,adsFilterMarker)
	if err = os.WriteFile(path,[]byte("unknown\n"),0600);err!=nil{t.Fatal(err)}
	if _,err=adsSelectedListAt(home);err==nil{t.Fatal("invalid marker silently defaulted")}
	if err=os.Remove(path);err!=nil{t.Fatal(err)}
	foreign:=filepath.Join(home,"foreign")
	if err=os.WriteFile(foreign,[]byte("normal\n"),0600);err!=nil{t.Fatal(err)}
	if err=os.Symlink(foreign,path);err!=nil{t.Fatal(err)}
	if _,err=adsSelectedListAt(home);err==nil{t.Fatal("symlink marker accepted")}
	if err=adsWriteFilter(home,adsBase);err==nil{t.Fatal("foreign marker replaced")}
	b,_:=os.ReadFile(foreign)
	if string(b)!="normal\n"{t.Fatal("foreign file changed")}
}

func TestADSFilterTransition(t *testing.T) {
	old,_:=adsListByName("pro")
	next,_:=adsListByName("normal")
	for _,tc:=range []struct{
		name,fail string
		want []string
		ok bool
	}{
		{"success","",[]string{"validate-pro","validate-normal","ready-pro","stop","launch-normal","ready-normal","commit-normal"},true},
		{"old invalid","validate-pro",[]string{"validate-pro"},false},
		{"candidate invalid","validate-normal",[]string{"validate-pro","validate-normal"},false},
		{"old ambiguous","ready-pro",[]string{"validate-pro","validate-normal","ready-pro"},false},
		{"stop ambiguous","stop",[]string{"validate-pro","validate-normal","ready-pro","stop"},false},
		{"new launch error","launch-normal",[]string{"validate-pro","validate-normal","ready-pro","stop","launch-normal","stop","launch-pro","ready-pro"},false},
		{"new health error","ready-normal",[]string{"validate-pro","validate-normal","ready-pro","stop","launch-normal","ready-normal","stop","launch-pro","ready-pro"},false},
		{"commit error","commit-normal",[]string{"validate-pro","validate-normal","ready-pro","stop","launch-normal","ready-normal","commit-normal","stop","launch-pro","ready-pro"},false},
	}{
		t.Run(tc.name,func(t *testing.T){
			var events []string
			call:=func(s string)error{events=append(events,s);if s==tc.fail{return errors.New("fixture failure")};return nil}
			selected:=old
			ops:=adsFilterOps{
				validate:func(l adsList)error{return call("validate-"+l.Name)},
				ready:func(l adsList)bool{return call("ready-"+l.Name)==nil},
				stop:func()error{return call("stop")},
				launch:func(l adsList)error{return call("launch-"+l.Name)},
				commit:func(l adsList)error{if e:=call("commit-"+l.Name);e!=nil{return e};selected=l;return nil},
			}
			e:=adsFilterTransition(old,next,ops)
			if (e==nil)!=tc.ok||!reflect.DeepEqual(events,tc.want){t.Fatalf("err=%v events=%v want=%v",e,events,tc.want)}
			if tc.ok&&selected!=next||!tc.ok&&selected!=old{t.Fatalf("selected %+v",selected)}
		})
	}
}
