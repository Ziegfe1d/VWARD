package main

import (
	"context"
	"testing"
	"time"

	lc "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlifecycle"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

type explicitPortableFixture struct{ writes int }

func (f *explicitPortableFixture) Inventory(context.Context) (lifecycleInventory, bool) {
	return lifecycleInventory{request: lc.Request{Op: "portable-import"}, pending: true}, true
}
func (f *explicitPortableFixture) ApplyFixture(context.Context, string) lc.Result {
	f.writes++
	return lc.Result{State: "committed"}
}
func (f *explicitPortableFixture) RecoverFixture(context.Context) lc.Result {
	f.writes++
	return lc.Result{State: "committed"}
}

func TestExplicitPortableImportIsNotAnAdaptiveOperation(t *testing.T) {
	source := &explicitPortableFixture{}
	got := lifecycleCycle(context.Background(), source, &ndm.Model{}, true, false, time.Now())
	if got.State != "hold" || got.Reason != "explicit_import_only" || source.writes != 0 {
		t.Fatalf("adaptive worker must not apply or recover a manual import: %+v writes=%d", got, source.writes)
	}
}
