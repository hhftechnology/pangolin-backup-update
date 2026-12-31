package hostssh

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

func TestHelperVersionRunsOneFixedCommand(t *testing.T) {
	cfg, observed, _ := fixtureServer(t, "v1.1.0\n", "", 0, false)
	version, err := HelperVersion(t.Context(), cfg)
	if err != nil || version != "v1.1.0" {
		t.Fatalf("version %q, %v", version, err)
	}
	if got := <-observed; got != HelperVersionCommand {
		t.Fatalf("ran %q", got)
	}
}

func TestHelperVersionAcceptsBuildNames(t *testing.T) {
	for _, v := range []string{"v12.0.3", "dev-01bc1ce24dec", "dev-01bc1ce24dec-next", "ci-01bc1ce24dec", "dev"} {
		cfg, _, _ := fixtureServer(t, v+"\n", "", 0, false)
		if got, err := HelperVersion(t.Context(), cfg); err != nil || got != v {
			t.Fatalf("%s: %q %v", v, got, err)
		}
	}
}

// A helper from before v1.1.0 answers "root version" with its usage and exit
// status 2, so it is reported as an older helper, never as a match.
func TestHelperVersionRefusesAnOlderHelper(t *testing.T) {
	for _, tc := range []struct {
		name, stdout, stderr string
		exit                 uint32
	}{
		{"usage", "", "usage: pabu-host root check STACK DIGEST", 2},
		{"empty", "", "", 0},
		{"two lines", "v1.1.0\nv1.2.0\n", "", 0},
		{"not a version", "latest\n", "", 0},
		{"injected text", "v1.1.0; rm -rf /\n", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _, _ := fixtureServer(t, tc.stdout, tc.stderr, tc.exit, false)
			if v, err := HelperVersion(t.Context(), cfg); !errors.Is(err, ErrNoHelperVersion) || v != "" {
				t.Fatalf("got %q %v", v, err)
			}
		})
	}
}

func TestHelperVersionNamesWhatFailed(t *testing.T) {
	cfg, _, auth := fixtureServer(t, "v1.1.0\n", "", 0, false)
	wrong := cfg
	wrong.HostKeyFingerprint = "SHA256:" + strings.Repeat("A", 43)
	if _, err := HelperVersion(t.Context(), wrong); !errors.Is(err, ErrHostKey) {
		t.Fatalf("wrong pin: %v", err)
	}
	if auth.Load() != 0 {
		t.Fatal("authenticated before the pin matched")
	}
	other := cfg
	other.User = "someone"
	if _, err := HelperVersion(t.Context(), other); !errors.Is(err, ErrConnection) || errors.Is(err, ErrUnreachable) {
		t.Fatalf("refused sign-in: %v", err)
	}
}

func TestUnreachablePortIsNamed(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	cfg, _, _ := fixtureServer(t, "v1.1.0\n", "", 0, false)
	cfg.Address = addr
	cfg.Timeout = 2 * time.Second
	_, err = HelperVersion(t.Context(), cfg)
	if !errors.Is(err, ErrUnreachable) || !errors.Is(err, ErrConnection) {
		t.Fatalf("closed port: %v", err)
	}
	// A filtered port that never answers runs into the deadline instead.
	ctx, cancel := context.WithTimeout(t.Context(), time.Nanosecond)
	defer cancel()
	time.Sleep(time.Millisecond)
	if _, err := HelperVersion(ctx, cfg); err == nil {
		t.Fatal("expired context connected")
	}
}
