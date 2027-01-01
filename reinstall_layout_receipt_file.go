package main

// Root and one basename must be explicit. No default paths, authority,
// write access, or production caller. Caller cannot infer ownership from
// successfully decoded bytes alone.
import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

func readLayoutReceiptAt(dir, name string) (layoutPlanEvidence, error) {
	var zero layoutPlanEvidence
	bad := errors.New("unconfirmed layout receipt file")
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return zero, bad
	}
	start, err := os.Lstat(dir)
	if err != nil || !layoutPrivateDir(start) {
		return zero, bad
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return zero, err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !layoutPrivateDir(opened) || !os.SameFile(start, opened) || !start.ModTime().Equal(opened.ModTime()) {
		return zero, bad
	}
	info, err := root.Lstat(name)
	if err != nil || info.Size() < 0 || info.Size() > layoutReceiptInputMax || !layoutSameDevice(opened, info) {
		return zero, bad
	}
	e := layoutFileEvidence{Mode: 0600, Size: info.Size()}
	if !layoutFileMatches(info, e) {
		return zero, bad
	}
	var proof layoutPlanEvidence
	err = withVerifiedLayoutFile(root, name, info, e, func(f *os.File) error {
		// In addition to the parser ceiling, require exactly the size
		// observed before opening the descriptor.
		reader := &io.LimitedReader{R: f, N: e.Size + 1}
		decoded, err := parseLayoutReceipt(reader)
		if err != nil {
			return err
		}
		if reader.N != 1 {
			return bad
		}
		proof = decoded
		return nil
	})
	if err != nil {
		return zero, err
	}
	if !layoutAreaStillMatches(&layoutAreaInspection{path: dir, start: start}) {
		return zero, bad
	}
	return proof, nil
}
