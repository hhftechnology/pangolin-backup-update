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
