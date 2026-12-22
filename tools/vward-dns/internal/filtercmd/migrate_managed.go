package filtercmd

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

const oldBegin = "! VWARD ADS & PRIVACY GUARD BEGIN"
const oldEnd = "! VWARD ADS & PRIVACY GUARD END"
const oldOwner = "! ownership: VWARD managed rules only"

func readMigrationLines(r io.Reader, each func(string) error) error {
	l := &io.LimitedReader{R: r, N: maxRuleBytes + 1}
	s := bufio.NewScanner(l)
	s.Buffer(make([]byte, 1024), 4096)
	for s.Scan() {
		if err := each(s.Text()); err != nil {
			return err
		}
	}
	if err := s.Err(); err != nil {
		return err
	}
	if l.N == 0 {
		return errors.New("legacy rules input exceeds limit")
	}
	return nil
}

func oldManagedBlock(r io.Reader) ([]string, error) {
	var rules []string
	state := 0
	err := readMigrationLines(r, func(s string) error {
		switch s {
		case oldBegin:
			if state != 0 {
				return errors.New("duplicate or nested managed block")
			}
			state = 1
		case oldEnd:
			if state != 1 {
				return errors.New("unexpected managed block end")
			}
			state = 2
		default:
			if state == 1 {
				if len(rules) >= maxRules {
					return errors.New("too many managed rules")
				}
				rules = append(rules, s)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if state != 2 {
		return nil, errors.New("managed block missing or incomplete")
	}
	return rules, nil
}

func oldGeneratedRules(r io.Reader) ([]string, error) {
	var rules []string
	owner := 0
	err := readMigrationLines(r, func(s string) error {
		if s == oldOwner {
			owner++
		}
		if s == oldBegin || s == oldEnd {
			return errors.New("published markers in generated record")
		}
		if strings.TrimSpace(s) == "" || strings.HasPrefix(s, "!") || strings.HasPrefix(s, "#") {
			return nil
		}
		if len(rules) >= maxRules {
			return errors.New("too many generated rules")
		}
		rules = append(rules, s)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if owner != 1 {
		return nil, errors.New("generated ownership marker missing or ambiguous")
	}
	return rules, nil
}

func convertManaged(published, generated io.Reader) ([]byte, int, error) {
	p, err := oldManagedBlock(published)
	if err != nil {
		return nil, 0, err
	}
	g, err := oldGeneratedRules(generated)
	if err != nil {
		return nil, 0, err
	}
	if !slices.Equal(p, g) {
		return nil, 0, errors.New("published block changed since generation")
	}
	var buf bytes.Buffer
	seen := make(map[string]bool, len(g))
	for _, line := range g {
		mode, name := "exact", line
		if strings.HasPrefix(line, "||") && strings.HasSuffix(line, "^") {
			mode = "suffix"
			name = line[2 : len(line)-1]
		}
		if !validName(name) || hostname(name) != name {
			return nil, 0, errors.New("unsupported managed rule")
		}
		k := mode + " " + name
		if seen[k] {
			return nil, 0, errors.New("duplicate generated rule")
		}
		seen[k] = true
		fmt.Fprintln(&buf, "block "+k)
	}
	if _, err = parseRules(bytes.NewReader(buf.Bytes())); err != nil {
		return nil, 0, err
	}
	return buf.Bytes(), len(g), nil
}

func openOwnedMigrationInput(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Geteuid()) || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() > maxRuleBytes {
		return nil, errors.New("legacy input must be an owned non-writable-to-others bounded file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	now, err := f.Stat()
	if err != nil || !os.SameFile(info, now) {
		_ = f.Close()
		return nil, errors.New("legacy input changed while opening")
	}
	return f, nil
}

func installMigratedPolicy(dst string, body []byte) error {
	if err := privateControlPath(dst); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(dst), ".managed-filter-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(body)
	serr := f.Sync()
	cerr := f.Close()
	if err = errors.Join(werr, serr, cerr); err != nil {
		return err
	}
	// Publish atomically without replacing an existing policy or symlink.
	if err = os.Link(f.Name(), dst); err != nil {
		return err
	}
	return syncBindingDir(dst)
}

func runManagedMigration(args []string) error {
	fs := flag.NewFlagSet("migrate-managed", flag.ContinueOnError)
	src := fs.String("published", "", "explicit local export of legacy user_rules, one rule per line")
	rec := fs.String("generated", "", "VWARD-generated local rules file")
	out := fs.String("out", "", "new policy path in a private directory")
	preview := fs.Bool("preview", false, "validate matching local records and report count without writing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !*preview && fs.NArg() == 0 && *src == "" && *rec == "" && *out == "" {
		fmt.Println("state=no_legacy_input")
		return nil
	}
	if fs.NArg() != 0 || *src == "" || *rec == "" {
		return errors.New("requires published and generated input paths")
	}
	if *preview && *out != "" {
		return errors.New("preview does not take an output path")
	}
	if !*preview && *out == "" {
		return errors.New("creation requires a private output path")
	}
	p, err := openOwnedMigrationInput(*src)
	if err != nil {
		return err
	}
	defer p.Close()
	g, err := openOwnedMigrationInput(*rec)
	if err != nil {
		return err
	}
	defer g.Close()
	body, n, err := convertManaged(p, g)
	if err != nil {
		return err
	}
	if n == 0 {
		fmt.Println("state=no_managed_rules")
		return nil
	}
	if *preview {
		fmt.Printf("state=preview_only count=%d\n", n)
		return nil
	}
	if err = installMigratedPolicy(*out, body); err != nil {
		return err
	}
	fmt.Printf("state=local_policy_created count=%d\n", n)
	return nil
}
