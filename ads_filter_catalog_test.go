package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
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

func TestADSFilterPinnedSnapshots(t *testing.T) {
	home:=os.Getenv("VWARD_ADS_CATALOG_FIXTURE")
	if home==""{t.Skip("pinned catalogue fixture only in lab CI")}
	for _,tc:=range []struct{name string;count int}{
		{"pro",241597},{"normal",196097},{"oisd-small",70760},
	}{
		t.Run(tc.name,func(t *testing.T){
			l,ok:=adsListByName(tc.name);if !ok{t.Fatal(tc.name)}
			base,n,e:=adsLoadPinned(adsFilterPath(home,l),l)
			if e!=nil||n!=tc.count{t.Fatalf("count=%d error=%v want=%d",n,e,tc.count)}
			base.ExcludeZone("hihonor.com","honor.com")
			for _,p:=range adsProfiles{
				extra,e:=adsExtraAt(p,base,home);if e!=nil{t.Fatal(e)}
				for _,x:=range []struct{name string;block bool}{
					{"googleads.g.doubleclick.net.",true},
					{"www.youtube.com.",false},
					{"yandex.ru.",false},
				}{
					if got:=adsBlockedWithCustom(base,extra,nil,x.name,nil);got!=x.block{
						t.Fatalf("profile=%s name=%s got=%t want=%t",p.label,x.name,got,x.block)
					}
				}
			}
			t.Logf("FILTER_SOURCE %s verified_entries=%d",l.Name,n)
		})
	}
}

func TestADSFilterRejectWrongDigest(t *testing.T) {
	home:=t.TempDir()
	path:=adsFilterPath(home,adsBase)
	var text strings.Builder
	for i:=0;i<10000;i++{fmt.Fprintf(&text,"entry-%05d.invalid\n",i)}
	if e:=os.WriteFile(path,[]byte(text.String()),0600);e!=nil{t.Fatal(e)}
	if _,_,e:=adsLoadPinned(path,adsBase);e==nil||!strings.Contains(e.Error(),"контрольная сумма"){t.Fatalf("wrong digest accepted or wrong rejection: %v",e)}
	foreign:=filepath.Join(home,"foreign.txt")
	if e:=os.WriteFile(foreign,[]byte("ignored.invalid\n"),0600);e!=nil{t.Fatal(e)}
	os.Remove(path)
	if e:=os.Symlink(foreign,path);e!=nil{t.Fatal(e)}
	if _,_,e:=adsLoadPinned(path,adsBase);e==nil{t.Fatal("symlink accepted")}
}

func TestADSFilterHealthIdentity(t *testing.T) {
	for _,p:=range adsProfiles {
		for _,l:=range adsCatalog(){
			msg:=adsHealthTierFor(p,l)+" queries=0 blocked=0"
			if !adsHealthMatchesFor(p,msg,true,l){t.Fatalf("health identity rejected %s/%s",l.Name,p.label)}
			for _,other:=range adsCatalog(){if other!=l&&adsHealthMatchesFor(p,msg,true,other){t.Fatalf("wrong filter accepted: %s as %s",l.Name,other.Name)}}
		}
	}
}

func TestADSFilterReadOnlyLegacyConfig(t *testing.T) {
	dir:=t.TempDir()
	t.Setenv("VWARD_CONFIG",filepath.Join(dir,"config.json"))
	home:=filepath.Join(dir,"ads")
	for _,args:=range [][]string{{"list"},{"status"}} {
		if e:=adsFilterReadCLI(args);e!=nil{t.Fatal(e)}
	}
	if _,e:=os.Lstat(home);!os.IsNotExist(e){t.Fatalf("read-only command created data directory: %v",e)}
	if e:=adsFilterReadCLI([]string{"check","normal"});e==nil{t.Fatal("unavailable cache reported valid")}
	if _,e:=os.Lstat(home);!os.IsNotExist(e){t.Fatalf("check created data directory: %v",e)}
}

func TestADSFilterRollbackFailureReported(t *testing.T) {
	old,_:=adsListByName("pro")
	next,_:=adsListByName("normal")
	commits,stops:=0,0
	ops:=adsFilterOps{
		validate:func(adsList)error{return nil},
		ready:func(adsList)bool{return true},
		stop:func()error{stops++;if stops==2{return errors.New("unknown runtime")};return nil},
		launch:func(adsList)error{return errors.New("fixture launch")},
		commit:func(adsList)error{commits++;return nil},
	}
	e:=adsFilterTransition(old,next,ops)
	if e==nil||!strings.Contains(e.Error(),"откат не подтверждён")||commits!=0{t.Fatalf("err=%v commits=%d",e,commits)}
}

func TestADSFilterForeignNewCacheRefusal(t *testing.T) {
	home:=t.TempDir()
	for _,name:=range []string{"normal","oisd-small"}{
		l,_:=adsListByName(name)
		path:=adsFilterPath(home,l)
		before:=[]byte("foreign.local.invalid\n")
		if e:=os.WriteFile(path,before,0600);e!=nil{t.Fatal(e)}
		st,_:=os.Stat(path)
		for _,force:=range []bool{false,true}{
			e:=adsDownloadWith(defaults(),path,l,force)
			if e==nil||!strings.Contains(e.Error(),"существующий список не подтверждён"){t.Fatalf("%s force=%t err=%v",name,force,e)}
			got,_:=os.ReadFile(path);after,_:=os.Stat(path)
			if string(got)!=string(before)||!os.SameFile(st,after){t.Fatalf("foreign file changed %s",name)}
		}
	}
}
