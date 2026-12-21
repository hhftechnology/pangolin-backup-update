package rescueboot

import "testing"

func TestCrowdSecProofRequiresRestoredBanAndUnlistedComparison(t *testing.T) {
	f := CrowdSecFixture{BouncerKey: "private-fixture-key-not-real", DeniedIP: "192.0.2.11", UnlistedIP: "192.0.2.42"}
	if !f.valid() {
		t.Fatal("valid fixture rejected")
	}
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"expected archived ban", `{"new":[{"scope":"Ip","value":"192.0.2.11","type":"ban"}]}`, true},
		{"missing ban", `{"new":[{"scope":"Ip","value":"192.0.2.12","type":"ban"}]}`, false},
		{"different action", `{"new":[{"scope":"Ip","value":"192.0.2.11","type":"captcha"}]}`, false},
		{"blocked comparison", `{"new":[{"scope":"Ip","value":"192.0.2.11","type":"ban"},{"scope":"Ip","value":"192.0.2.42","type":"ban"}]}`, false},
		{"range overlaps comparison", `{"new":[{"scope":"Ip","value":"192.0.2.11","type":"ban"},{"scope":"Range","value":"192.0.2.0/24","type":"ban"}]}`, false},
		{"empty decisions", `{"new":[]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := checkCrowdSecDecisions([]byte(tc.body), f); (err == nil) != tc.ok {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
	f.BouncerKey = "bad\nHeader: injected"
	if f.valid() {
		t.Fatal("accepted an unsafe bouncer credential")
	}
}
