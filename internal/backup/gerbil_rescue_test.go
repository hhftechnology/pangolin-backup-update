package backup

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestRelayRecoveryRequiresMatchingWireGuardIdentity(t *testing.T) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	private := base64.StdEncoding.EncodeToString(key.Bytes())
	public := base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	if body, err := checkRelayIdentity([]byte(private+"\r\n"), public); err != nil || string(body) != private+"\n" {
		t.Fatal("did not preserve the canonical validated relay identity")
	}
	for _, invalid := range []string{" " + private, private + "\n\n", strings.Repeat("A", 43) + "="} {
		if _, err := checkRelayIdentity([]byte(invalid), public); err == nil {
			t.Fatal("accepted a malformed relay key")
		}
	}
	if _, err := checkRelayIdentity([]byte(private), private); err == nil {
		t.Fatal("accepted an unrelated public key")
	}
}
func TestOptionalRelayStaysOnInternalNetworkAndDoesNotPublishPorts(t *testing.T) {
	relay := RescueRelay{Hostname: "relay.fixture.test"}
	raw, err := httpsRescueCompose("pangolin.fixture.test", "1000:1000", HTTPSRescueProfile{Relay: &relay})
	if err != nil {
		t.Fatal(err)
	}
	var layout struct {
		Services map[string]struct {
			Image       string
			PullPolicy  string   `json:"pull_policy"`
			CapAdd      []string `json:"cap_add"`
			Volumes     []string
			Tmpfs       []string
			Command     []string
			Ports       []string
			NetworkMode string `json:"network_mode"`
		}
		Networks map[string]map[string]bool
	}
	if err := json.Unmarshal(raw, &layout); err != nil {
		t.Fatal(err)
	}
	gerbil := layout.Services["gerbil"]
	if len(layout.Services) != 3 || !layout.Networks["rehearsal"]["internal"] ||
		gerbil.Image != GerbilRescueImage || gerbil.PullPolicy != "never" || len(gerbil.CapAdd) != 1 || gerbil.CapAdd[0] != "NET_ADMIN" ||
		len(gerbil.Volumes) != 0 || len(gerbil.Tmpfs) != 1 || !strings.HasPrefix(gerbil.Tmpfs[0], "/run:") || len(gerbil.Ports) != 0 || gerbil.NetworkMode != "" {
		t.Fatal("relay exceeded the isolated service boundary")
	}
}
