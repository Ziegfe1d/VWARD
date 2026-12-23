package domaininventory

import (
	"bytes"
	"context"
	"errors"
)

// ReadImportConfiguration is bounded and keeps full config private. Only the two
// native read verbs are exposed; the caller must independently verify a match.
func ReadImportConfiguration(saved bool) (string, error) {
	v := running
	if saved {
		v = startup
	}
	b, e := execReader("/bin/ndmc")(context.Background(), v)
	if e != nil {
		return "", e
	}
	return string(b), nil
}

// CanonicalImportFrame requires one unreferenced target in the returned frame;
// this proves no textual references in that image, not global authorisation.
func CanonicalImportFrame(raw, group string) (string, error) {
	if !name.MatchString(group) {
		return "", errShape
	}
	x, e := summarize([]byte(raw), group)
	if e != nil {
		return "", e
	}
	if !x.scope.Declared || x.scope.OtherMentions != 0 || x.scope.RouteMentions != 0 {
		return "", errors.New("import target not isolated")
	}
	return string(bytes.ReplaceAll([]byte(raw), []byte("\r\n"), []byte("\n"))), nil
}
