package filtercmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareServicePlanFromSavedAddresses(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	catalog := filepath.Join(root, "doh-catalog.private")
	request := filepath.Join(root, "request.private")
	output := filepath.Join(root, "plan.private")
	save := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	save(catalog, "VWARD_DOH_CATALOG_V1\t6\ns1\thttps://shared.example/first-private/dns-query\ns2\thttps://shared.example/second-private/dns-query\n")
	var contextText = "{\"schema\":1,\"revision\":6,\"upstreams\":[{\"id\":\"s1\",\"bootstrap\":\"192.0.2.1\"},{\"id\":\"s2\",\"bootstrap\":\"2001:db8::2\"}],\"bindings\":[{\"id\":\"alpha.example\",\"server\":\"s1\",\"domains\":[\"alpha.example\",\"media.alpha.example\"]},{\"id\":\"beta.example\",\"server\":\"s2\",\"domains\":[\"beta.example\"]}]}"
	save(request, contextText)
	args := []string{"prepare-service-plan", "-catalog", catalog, "-request", request, "-output", output}
	if err := run(args); err != nil {
		t.Fatalf("valid two-service plan: %v", err)
	}
	raw, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(output)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("output is not private")
	}
	if !bytes.Contains(raw, []byte("first-private")) || !bytes.Contains(raw, []byte("second-private")) ||
		!bytes.Contains(raw, []byte("alpha.example")) || !bytes.Contains(raw, []byte("beta.example")) {
		t.Fatal("catalog not exported by stable service id")
	}
	if err := run(args); err == nil {
		t.Fatal("existing plan replaced")
	}
	data, _ := os.ReadFile(output)
	if !bytes.Equal(data, raw) {
		t.Fatal("failed attempt changed existing evidence")
	}
	for _, bad := range []string{
		strings.Replace(contextText, "\"revision\":6", "\"revision\":5", 1),
		strings.Replace(contextText, "s2\",\"bootstrap", "s9\",\"bootstrap", 1),
		strings.Replace(contextText, "media.alpha.example", "beta.example", 1),
		strings.Replace(contextText, "\"id\":\"beta.example\"", "\"id\":\"alpha.example\"", 1),
	} {
		save(request, bad)
		err := run(append(args[:len(args)-1], filepath.Join(root, "bad.private")))
		if err == nil || strings.Contains(err.Error(), "-private/dns-query") {
			t.Fatal("refusal exposed secret or did not refuse")
		}
		if _, err := os.Stat(filepath.Join(root, "bad.private")); !os.IsNotExist(err) {
			t.Fatal("failed plan left files")
		}
	}
	if _, err := checkedPreparedInput(output, catalog); err != nil {
		t.Fatalf("fresh prepared plan refused: %v", err)
	}
	latest, _ := os.ReadFile(catalog)
	save(catalog, strings.Replace(string(latest), "first-private", "shadow-private", 1))
	if _, err := checkedPreparedInput(output, catalog); err == nil {
		t.Fatal("silently accepted a changed catalog under the same revision")
	}
	save(catalog, string(latest))
	if current, _ := os.ReadFile(catalog); !bytes.Contains(current, []byte("VWARD_DOH_CATALOG_V1\t6")) {
		t.Fatal("export modified the catalog")
	}
}
