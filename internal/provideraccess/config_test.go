package provideraccess

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfiguredZones(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"edge", "parentkey", "parentsecret", "childkey", "childsecret"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fixture-"+name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	id := "0123456789abcdef0123456789abcdef"
	b, err := Parse(`[
		{"provider":"cloudflare","zone":"example.net","zoneId":"`+id+`","tokenRef":"edge"},
		{"provider":"porkbun","zone":"example.org","apiKeyRef":"parentkey","secretKeyRef":"parentsecret"},
		{"provider":"porkbun","zone":"child.example.org","apiKeyRef":"childkey","secretKeyRef":"childsecret"}
	]`, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ p, name, id, zone, key string }{
		{"cloudflare", "app.example.net", id, "example.net", "fixture-edge"},
		{"cloudflare", "*.development.example.net", id, "example.net", "fixture-edge"},
		{"porkbun", "example.org", "", "example.org", "fixture-parentkey"},
		{"porkbun", "a.child.example.org", "", "child.example.org", "fixture-childkey"},
	} {
		got, err := b.Resolve(c.p, c.name, c.id)
		if err != nil || got.Zone != c.zone || got.CloudflareToken+got.PorkbunAPIKey != c.key {
			t.Fatal("scoped credentials not resolved")
		}
	}
	for _, name := range []string{"notexample.net", "example.net.attacker.net", "*.other-example.net", "app.*.example.net"} {
		if b.Configured("cloudflare", name, id) {
			t.Fatal("out-of-zone host accepted")
		}
	}
	if b.Configured("porkbun", "*.example.org", "") {
		t.Fatal("Porkbun wildcard owner should remain a manual check")
	}
	if b.Configured("cloudflare", "*.example.net", strings.Repeat("a", 32)) {
		t.Fatal("other zone ID was accepted")
	}
}
func TestRejectAndRedact(t *testing.T) {
	dir := t.TempDir()
	for _, raw := range []string{`null`, `[] true`, `[{"provider":"manual"}]`, `[{"provider":"porkbun","zone":"example.org","apiKeyRef":"../key","secretKeyRef":"secret"}]`, `[{"token":"never-copy-me"}]`} {
		if _, err := Parse(raw, dir); !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "never-copy-me") {
			t.Fatal("did not reject invalid config safely")
		}
	}
	const valid = `[{"provider":"cloudflare","zone":"example.net","zoneId":"0123456789abcdef0123456789abcdef","tokenRef":"edge"}]`
	b, err := Parse(valid, dir)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "edge")); err != nil {
		t.Skip("symlinks unavailable")
	}
	if _, err = b.Resolve("cloudflare", "example.net", "0123456789abcdef0123456789abcdef"); !errors.Is(err, ErrUnavailable) {
		t.Fatal("followed escaping secret symlink")
	}
}

func TestRejectInRootSecretAliases(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "operator_token"), []byte("fixture-only"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("operator_token", filepath.Join(dir, "edge")); err != nil {
		t.Skip("symlinks unavailable")
	}
	const id = "0123456789abcdef0123456789abcdef"
	bindings, err := Parse(`[{"provider":"cloudflare","zone":"example.net","zoneId":"`+id+`","tokenRef":"edge"}]`, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bindings.Resolve("cloudflare", "example.net", id); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected direct-file enforcement, got %v", err)
	}
}
