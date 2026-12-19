package notices

import (
	"net/netip"
	"strings"
	"testing"
)

func TestEndpointHostRules(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://hooks.example.net/notify":               true,
		"https://hooks.example.net:443/notify":           true,
		"https://hooks.example.net:8443/x":               false,
		"https://localhost/notify":                       false,
		"https://1.1.1.1/notify":                         false,
		"https://bad_label.example.net/notify":           false,
		"https://" + strings.Repeat("a.", 130) + "net/x": false,
		"https://hooks.example.net/a/../b":               false,
		"https://hooks.example.net/a//b":                 false,
		"https://user@hooks.example.net/x":               false,
		"https://hooks.example.net/x?token=1":            false,
		"https://hooks.example.net/x#frag":               false,
		"http://hooks.example.net/x":                     false,
	} {
		if _, err := endpointHost(raw); (err == nil) != ok {
			t.Errorf("endpointHost(%q) error %v", raw, err)
		}
	}
	for addr, want := range map[string]bool{
		"1.1.1.1": true, "2606:4700::1111": true, "::ffff:1.1.1.1": false,
		"fe80::1": false, "2001:db8::1": false, "10.0.0.1": false, "198.51.100.4": false,
	} {
		if got := publicIP(netip.MustParseAddr(addr)); got != want {
			t.Errorf("publicIP(%s) = %t", addr, got)
		}
	}
	if publicIP(netip.Addr{}) {
		t.Error("an empty address counted as public")
	}
	for addr, want := range map[string]bool{"1.1.1.1": true, "203.0.113.9": false, "2606:4700::1111": false, "nope": false} {
		if _, got := publicIPv4(addr); got != want {
			t.Errorf("publicIPv4(%s) = %t", addr, got)
		}
	}
	if !controlChar("a\x7fb") || controlChar("plain") {
		t.Error("control character check")
	}
}
