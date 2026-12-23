package recovery

import (
	"path/filepath"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

type importSaveReader struct{ calls int }

func (r *importSaveReader) Read(_ []string) (*ndm.Model, error) {
	r.calls++
	return nil, nil
}

func TestImportRecoveryWillNotInferDurableSave(t *testing.T) {
	j := &journal.Journal{Dir: filepath.Join(t.TempDir(), "journal")}
	p := journal.Pending{Op: "import-save", RequireSaveProof: true,
		Pre: map[string]string{"group:list": "pre"}, Post: map[string]string{"group:list": "post"}}
	if err := j.Begin(p); err != nil {
		t.Fatal(err)
	}
	r := &importSaveReader{}
	results, err := Run(r, j, true)
	if err != nil || len(results) != 1 || results[0].Now != "open" || j.State(p.Op) != "pending" || r.calls != 0 {
		t.Fatalf("unproven save must never be inferred or replayed: results=%+v err=%v state=%s calls=%d", results, err, j.State(p.Op), r.calls)
	}
	if err := j.Gate(); err == nil {
		t.Fatal("unconfirmed import did not block a second operation")
	}
}
