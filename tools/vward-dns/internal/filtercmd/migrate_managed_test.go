package filtercmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedMigration(t *testing.T) {
	gen := oldOwner + "\nexact.test\n||suffix.test^\n"
	src := "@@||keep-this-user-rule.test^\n" + oldBegin + "\nexact.test\n||suffix.test^\n" + oldEnd + "\n||other-user-rule.test^\n"
	data, n, err := convertManaged(strings.NewReader(src), strings.NewReader(gen))
	if err != nil || n != 2 || string(data) != "block exact exact.test\nblock suffix suffix.test\n" {
		t.Fatalf("invalid result n=%d err=%v %q", n, err, data)
	}
	rules, err := parseRules(bytes.NewReader(data))
	if err != nil || !rules.BlocksQuery("suffix.test") || !rules.BlocksQuery("x.suffix.test") || rules.BlocksQuery("x.exact.test") {
		t.Fatal("converted policy changed matching semantics")
	}
	for _, bad := range []string{src + src, strings.ReplaceAll(src, "exact.test", "edited.test"), strings.ReplaceAll(src, oldEnd, ""), strings.ReplaceAll(src, oldBegin, oldBegin+"\n"+oldBegin)} {
		if _, _, err := convertManaged(strings.NewReader(bad), strings.NewReader(gen)); err == nil {
			t.Fatal("invalid ownership evidence accepted")
		}
	}
	if _, _, err := convertManaged(strings.NewReader(src), strings.NewReader(strings.ReplaceAll(gen, oldOwner, ""))); err == nil {
		t.Fatal("missing generator marker accepted")
	}
}
func TestPolicyCreationDoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "filter.rules")
	data := []byte("block exact exact.test\n")
	if err := installMigratedPolicy(f, data); err != nil {
		t.Fatal(err)
	}
	if err := installMigratedPolicy(f, []byte("other")); err == nil {
		t.Fatal("old policy overwritten")
	}
	got, err := os.ReadFile(f)
	if err != nil || !bytes.Equal(data, got) {
		t.Fatal("policy changed")
	}
	info, err := os.Stat(f)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("policy is not private")
	}
	symlink := filepath.Join(dir, "symlink")
	if err = os.Symlink(f, symlink); err != nil {
		t.Fatal(err)
	}
	if err = installMigratedPolicy(symlink, []byte("other")); err == nil {
		t.Fatal("symlink accepted")
	}
}

func TestManagedMigrationPreviewOnlyReadsMatchingOwnedInputs(t *testing.T) {
	dir := t.TempDir()
	published := filepath.Join(dir, "published.txt")
	generated := filepath.Join(dir, "generated.txt")
	policy := filepath.Join(dir, "filter.rules")
	const known = "block exact untouched.test\n"
	const row = "||local-preview.test^\n"
	for name, data := range map[string]string{
		published: oldBegin + "\n" + row + oldEnd + "\n",
		generated: oldOwner + "\n" + row,
		policy:    known,
	} {
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"migrate-managed", "--preview", "--published", published, "--generated", generated}
	if err := run(args); err != nil {
		t.Fatalf("preview refused matching inputs: %v", err)
	}
	if err := run(append(append([]string{}, args...), "--out", filepath.Join(dir, "new.rules"))); err == nil {
		t.Fatal("preview accepted a write destination")
	}
	if err := os.WriteFile(generated, []byte(oldOwner+"\n||different.test^\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(args); err == nil {
		t.Fatal("preview accepted conflicting legacy records")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 3 {
		t.Fatalf("preview created a file: %v %v", entries, err)
	}
	got, err := os.ReadFile(policy)
	if err != nil || string(got) != known {
		t.Fatalf("preview modified an existing policy: %q %v", got, err)
	}
}
