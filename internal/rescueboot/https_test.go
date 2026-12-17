package rescueboot

import (
	"context"
	"errors"
	"slices"
	"testing"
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
