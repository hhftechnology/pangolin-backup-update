package provideraccess

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseRefusesUnsafeBindings(t *testing.T) {
	dir := t.TempDir()
	id := "0123456789abcdef0123456789abcdef"
	if b, err := Parse("", "relative"); err != nil || b == nil {
		t.Fatalf("empty config: %v", err)
	}
	cf := func(zone, zoneID, token string) string {
		return `{"provider":"cloudflare","zone":"` + zone + `","zoneId":"` + zoneID + `","tokenRef":"` + token + `"}`
	}
	pb := func(zone, key, secret string) string {
		return `{"provider":"porkbun","zone":"` + zone + `","apiKeyRef":"` + key + `","secretKeyRef":"` + secret + `"}`
	}
	for name, raw := range map[string]string{
		"single-label zone":    "[" + cf("localhost", id, "edge") + "]",
		"short zone ID":        "[" + cf("example.net", "abc", "edge") + "]",
		"repeated zone ID":     "[" + cf("example.net", id, "edge") + "," + cf("example.org", id, "edge2") + "]",
		"Cloudflare with key":  `[{"provider":"cloudflare","zone":"example.net","zoneId":"` + id + `","tokenRef":"edge","apiKeyRef":"k"}]`,
		"Porkbun with zone ID": `[{"provider":"porkbun","zone":"example.org","zoneId":"` + id + `","apiKeyRef":"k","secretKeyRef":"s"}]`,
		"same key and secret":  "[" + pb("example.org", "same", "same") + "]",
		"repeated zone":        "[" + pb("example.org", "k1", "s1") + "," + pb("example.org", "k2", "s2") + "]",
		"too long":             "[" + strings.Repeat(" ", 17<<10) + "]",
	} {
		if _, err := Parse(raw, dir); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	for _, secretDir := range []string{"relative", "/", "/tmp/../tmp"} {
		if _, err := Parse("["+cf("example.net", id, "edge")+"]", secretDir); !errors.Is(err, ErrInvalid) {
			t.Errorf("secret directory %q accepted", secretDir)
		}
	}
}

func TestResolveRefusesUnusableSecrets(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("spaced", "has a space\n")
	write("empty", "\n")
	write("huge", strings.Repeat("x", 9000))
	write("key", "fixture-key\n")
	if err := os.Mkdir(filepath.Join(dir, "folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := Parse(`[
		{"provider":"porkbun","zone":"spaced.example","apiKeyRef":"key","secretKeyRef":"spaced"},
		{"provider":"porkbun","zone":"empty.example","apiKeyRef":"empty","secretKeyRef":"key"},
		{"provider":"porkbun","zone":"huge.example","apiKeyRef":"huge","secretKeyRef":"key"},
		{"provider":"porkbun","zone":"folder.example","apiKeyRef":"folder","secretKeyRef":"key"},
		{"provider":"porkbun","zone":"missing.example","apiKeyRef":"key","secretKeyRef":"absent"}
	]`, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, zone := range []string{"spaced", "empty", "huge", "folder", "missing"} {
		if _, err := b.Resolve("porkbun", zone+".example", ""); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%s secret resolved: %v", zone, err)
		}
	}
	if _, err := b.Resolve("porkbun", "unknown.example", ""); !errors.Is(err, ErrUnavailable) {
		t.Error("resolved a zone with no binding")
	}
	gone, err := Parse(`[{"provider":"porkbun","zone":"key.example","apiKeyRef":"key","secretKeyRef":"key2"}]`, filepath.Join(dir, "absent"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gone.Resolve("porkbun", "key.example", ""); !errors.Is(err, ErrUnavailable) {
		t.Error("resolved from a missing secret directory")
	}
	var none *Bindings
	if none.Configured("porkbun", "key.example", "") {
		t.Error("nil bindings reported a configured zone")
	}
}
