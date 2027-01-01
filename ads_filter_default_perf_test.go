package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestADSDefaultFilterMemory(t *testing.T) {
	home:=os.Getenv("VWARD_ADS_CATALOG_FIXTURE")
	if home==""{t.Skip("pinned Pro fixture is only present in lab")}
	path:=filepath.Join(home,"pro.txt")
	runtime.GC()
	var before,after runtime.MemStats
	runtime.ReadMemStats(&before)
	start:=time.Now()
	p,n,e:=adsLoadPinned(path,adsBase)
	load:=time.Since(start)
	if e!=nil||n!=241597{t.Fatalf("entries=%d err=%v",n,e)}
	runtime.GC()
	runtime.ReadMemStats(&after)
	if !p.BlocksQuery("googleads.g.doubleclick.net")||p.BlocksQuery("not-a-real-name.invalid"){t.Fatal("default parity")}
	t.Logf("DEFAULT_FILTER entries=%d load_ns=%d retained_bytes=%d retained_objects=%d",n,load.Nanoseconds(),int64(after.HeapAlloc)-int64(before.HeapAlloc),int64(after.HeapObjects)-int64(before.HeapObjects))
	runtime.KeepAlive(p)
}
