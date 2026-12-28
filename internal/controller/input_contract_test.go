package controller

import (
	"net/http"
	"strings"
	"testing"
)

// F07: serviceIPv4 names the public address of a host reached over another
// SSH address. Repeating the SSH address is refused, so the field is never
// redundant; a direct-public host simply leaves it out.
func TestServiceIPv4MustDifferFromTheSSHAddress(t *testing.T) {
	entry := func(address, service string) string {
		return `{"lab":{"address":"` + address + `","sshUser":"pabu","hostKeyFingerprint":"` + fixturePin + `","serviceIPv4":"` + service + `"}}`
	}
	for _, raw := range []string{entry("93.184.216.34:22", "93.184.216.34"), entry("[::ffff:93.184.216.34]:22", "93.184.216.34")} {
		if _, err := parseEnrollments(raw); err == nil || !strings.Contains(err.Error(), "distinct") {
			t.Fatalf("%s accepted: %v", raw, err)
		}
	}
	for _, raw := range []string{
		entry("10.0.0.5:22", "93.184.216.34"),
		entry("93.184.216.40:22", "93.184.216.34"),
		`{"lab":{"address":"93.184.216.34:22","sshUser":"pabu","hostKeyFingerprint":"` + fixturePin + `"}}`,
	} {
		if _, err := parseEnrollments(raw); err != nil {
			t.Fatalf("%s refused: %v", raw, err)
		}
	}
}

// F08: the host API takes values exactly and refuses surrounding
// whitespace instead of trimming it. Empty, overlong, HTML and emoji names
// stay refused.
func TestHostFieldsAreTakenExactly(t *testing.T) {
	h, _ := inventoryFixture(t, InventoryOptions{})
	for name, change := range map[string]func(*hostPayload){
		"leading space in name":   func(p *hostPayload) { p.Name = " Origin" },
		"trailing space in name":  func(p *hostPayload) { p.Name = "Origin " },
		"tab in name":             func(p *hostPayload) { p.Name = "Origin\t" },
		"padded user":             func(p *hostPayload) { p.SSHUser = "pabu " },
		"padded fingerprint":      func(p *hostPayload) { p.HostKeyFingerprint = " " + fixturePin },
		"padded stack folder":     func(p *hostPayload) { p.StackPath = " /srv/pangolin" },
		"padded address":          func(p *hostPayload) { p.IP = "93.184.216.34 " },
		"empty name":              func(p *hostPayload) { p.Name = "" },
		"overlong name":           func(p *hostPayload) { p.Name = strings.Repeat("a", 65) },
		"html name":               func(p *hostPayload) { p.Name = "<b>Origin</b>" },
		"emoji name":              func(p *hostPayload) { p.Name = "Origin 🚀" },
		"padded credential label": func(p *hostPayload) { p.CredentialRef = "lab " },
	} {
		p := fixtureHost()
		change(&p)
		if w := inventoryRequest(t, h, http.MethodPost, "/hosts", p, inventoryOrigin, true); w.Code != http.StatusBadRequest {
			t.Errorf("%s answered %d", name, w.Code)
		}
	}
	p := fixtureHost()
	p.Name = "Origin VPS 1.2"
	assertStatus(t, inventoryRequest(t, h, http.MethodPost, "/hosts", p, inventoryOrigin, true), http.StatusCreated)
}
