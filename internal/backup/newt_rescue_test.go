package backup

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNewtProofLayoutKeepsWitnessOffTheGatewayNetwork(t *testing.T) {
	const marker = "abcdefghijklmnopqrstuvwxyz"
	profile := HTTPSRescueProfile{
		Origin: "https://pangolin.fixture.test:8443",
		Relay:  &RescueRelay{Hostname: "relay.fixture.test"}, FixtureMarker: marker,
	}
	raw, err := httpsRescueCompose("pangolin.fixture.test", "1000:1000", profile)
	if err != nil {
		t.Fatal(err)
	}
	var layout struct {
		Services map[string]map[string]json.RawMessage
		Networks map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal(raw, &layout); err != nil {
		t.Fatal(err)
	}
	witness, newt, edge := layout.Services["origin-proof"], layout.Services["newt"], layout.Services["tunnel-edge"]
	if string(witness["networks"]) == "" || strings.Contains(string(witness["networks"]), "rehearsal") ||
		!strings.Contains(string(witness["networks"]), RescueMarkerAddress) ||
		string(layout.Networks["marker"]["internal"]) != "true" || string(layout.Networks["rehearsal"]["internal"]) != "true" ||
		!strings.Contains(string(newt["networks"]), "marker") || !strings.Contains(string(newt["networks"]), "rehearsal") ||
		string(edge["network_mode"]) != `"service:gerbil"` {
		t.Fatal("the marker is not isolated behind only the Newt bridge")
	}
	for name, service := range layout.Services {
		if service["ports"] != nil || service["privileged"] != nil ||
			(name != "tunnel-edge" && service["network_mode"] != nil) {
			t.Fatalf("generated service %s escaped the private boundary", name)
		}
	}
	if newt["volumes"] != nil || strings.Contains(string(newt["environment"]), "NEWT_SECRET") ||
		string(newt["image"]) != `"`+NewtRescueImage+`"` || string(newt["pull_policy"]) != `"never"` {
		t.Fatal("Newt should get its credentials only after the isolation checks pass")
	}
}

// F10: the isolated edge answers on the origin's own port inside the
// internal network, so Newt dials the unchanged origin. It never publishes
// a port, adds a capability or runs privileged.
func TestRehearsalEdgeListensOnTheOriginPort(t *testing.T) {
	for origin, want := range map[string]struct {
		extra, sysctl string
	}{
		"https://pangolin.fixture.test":      {"--entrypoints.origin.address=:443", "443"},
		"https://pangolin.fixture.test:443":  {"--entrypoints.origin.address=:443", "443"},
		"https://pangolin.fixture.test:9443": {"--entrypoints.origin.address=:9443", ""},
		"https://pangolin.fixture.test:8443": {"", ""},
	} {
		profile := HTTPSRescueProfile{Origin: origin, Relay: &RescueRelay{Hostname: "relay.fixture.test"}, FixtureMarker: "abcdefghijklmnopqrstuvwxyz"}
		raw, err := httpsRescueCompose("pangolin.fixture.test", "1000:1000", profile)
		if err != nil {
			t.Fatal(err)
		}
		var layout struct {
			Services map[string]struct {
				Command  []string          `json:"command"`
				Sysctls  map[string]string `json:"sysctls"`
				CapAdd   []string          `json:"cap_add"`
				CapDrop  []string          `json:"cap_drop"`
				Ports    []string          `json:"ports"`
				Networks json.RawMessage   `json:"networks"`
				Env      map[string]string `json:"environment"`
			}
		}
		if err := json.Unmarshal(raw, &layout); err != nil {
			t.Fatal(err)
		}
		edge := layout.Services["traefik"]
		joined := strings.Join(edge.Command, " ")
		if !strings.Contains(joined, "--entrypoints.secure.address=:8443") {
			t.Fatalf("%s: private listener missing: %s", origin, joined)
		}
		if want.extra == "" && strings.Contains(joined, "entrypoints.origin") || want.extra != "" && !strings.Contains(joined, want.extra) {
			t.Fatalf("%s: edge command %s", origin, joined)
		}
		if got := edge.Sysctls["net.ipv4.ip_unprivileged_port_start"]; got != want.sysctl || len(edge.Sysctls) > 1 {
			t.Fatalf("%s: sysctls %v", origin, edge.Sysctls)
		}
		if len(edge.CapAdd) != 0 || len(edge.Ports) != 0 || len(edge.CapDrop) != 1 || edge.CapDrop[0] != "ALL" ||
			!strings.Contains(string(edge.Networks), "pangolin.fixture.test") {
			t.Fatalf("%s: edge escaped its boundary: %+v", origin, edge)
		}
		if layout.Services["newt"].Env["PANGOLIN_ENDPOINT"] != origin {
			t.Fatalf("%s: Newt was given another origin: %v", origin, layout.Services["newt"].Env)
		}
	}
}
