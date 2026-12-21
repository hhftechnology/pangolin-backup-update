package rescueboot

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestHTTPSProbeUsesOriginalAuthorityAndPrivatePortWithoutRedirects(t *testing.T) {
	for origin, dial := range map[string]string{
		"https://pangolin.fixture.test":      "pangolin.fixture.test:443:pangolin.fixture.test:8443",
		"https://pangolin.fixture.test:8443": "pangolin.fixture.test:8443:pangolin.fixture.test:8443",
	} {
		args, err := httpsProbeArgs(origin, "sha256//fixture", true)
		if err != nil {
			t.Fatal(err)
		}
		for _, pair := range [][]string{{"--pinnedpubkey", "sha256//fixture"}, {"--connect-to", dial},
			{"--noproxy", "*"}, {"--cacert", "/tmp/pabu-rehearsal-ca.pem"}, {"-H", "Origin: " + origin}} {
			index := slices.Index(args, pair[0])
			if index < 0 || index+1 >= len(args) || args[index+1] != pair[1] {
				t.Fatalf("probe missing %q in %v", pair, args)
			}
		}
		for _, forbidden := range []string{"--insecure", "-k", "--location", "-L"} {
			if slices.Contains(args, forbidden) {
				t.Fatalf("probe weakens TLS or follows redirects: %s", forbidden)
			}
		}
	}
}

func TestHTTPSProbeRequiresHealthAndExistingSetup(t *testing.T) {
	for _, mode := range []string{"ready", "first-run", "wrong-certificate"} {
		t.Run(mode, func(t *testing.T) {
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			err := waitHTTPS(ctx, func(_ context.Context, path string) ([]byte, error) {
				if mode == "wrong-certificate" {
					stop()
					return nil, errors.New("TLS validation failed")
				}
				if path == "/api/v1/" {
					return []byte(`{"message":"Healthy"}`), nil
				}
				if mode == "first-run" {
					stop()
					return []byte(`{"success":true,"data":{"complete":false}}`), nil
				}
				return []byte(`{"success":true,"data":{"complete":true}}`), nil
			})
			if (err == nil) != (mode == "ready") {
				t.Fatalf("unexpected result for %q: %v", mode, err)
			}
		})
	}
}

func TestRelayReadinessRejectsRegeneratedKey(t *testing.T) {
	for _, match := range []bool{true, false} {
		calls := 0
		err := waitRelay(t.Context(), "expected", func(_ context.Context, field string) ([]byte, error) {
			calls++
			switch field {
			case "public-key":
				if match {
					return []byte("expected\n"), nil
				}
				return []byte("generated\n"), nil
			case "listen-port":
				return []byte("51820\n"), nil
			default:
				t.Fatalf("readiness attempted an unsupported field %q", field)
			}
			return nil, nil
		})
		checks := 1
		if match {
			checks++
		}
		if (err == nil) != match || calls != checks {
			t.Fatalf("unexpected relay check: match=%v calls=%d err=%v", match, calls, err)
		}
	}
}

func TestRelayWaitsForUnconfiguredInterface(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	keys := 0
	err := waitRelay(ctx, "expected", func(_ context.Context, field string) ([]byte, error) {
		if field == "public-key" {
			keys++
			if keys == 1 {
				return []byte("(none)\n"), nil
			}
			return []byte("expected\n"), nil
		}
		if field != "listen-port" || keys != 2 {
			t.Fatalf("checked a port before confirming identity: %s", field)
		}
		return []byte("51820\n"), nil
	})
	if err != nil || keys != 2 {
		t.Fatalf("did not wait for the expected public key: keys=%d, %v", keys, err)
	}
}
