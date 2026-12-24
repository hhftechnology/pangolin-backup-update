package hostssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

const validReport = `{"version":1,"project":"pangolin","freeBytes":0,"ports":[{"protocol":"tcp","port":443,"busy":false},{"protocol":"udp","port":443,"busy":true}]}`

func TestReport(t *testing.T) {
	report, err := readReport([]byte(validReport))
	if err != nil {
		t.Fatal(err)
	}
	if report.Version != 1 || report.Project != "pangolin" || report.FreeBytes != 0 ||
		len(report.Ports) != 2 || report.Ports[0].Busy || !report.Ports[1].Busy {
		t.Fatalf("unexpected report: %+v", report)
	}
	empty, err := readReport([]byte(`{"version":1,"project":"pangolin","freeBytes":12,"ports":[]}`))
	if err != nil || len(empty.Ports) != 0 || empty.Ports == nil {
		t.Fatalf("empty list: %+v %v", empty, err)
	}
	for _, tc := range []struct{ name, js string }{
		{"empty dictionary", `{}`},
		{"unknown field", strings.Replace(validReport, `"freeBytes":0`, `"freeBytes":0,"token":"demo"`, 1)},
		{"wrong case", strings.Replace(validReport, "freeBytes", "FreeBytes", 1)},
		{"null collection", `{"version":1,"project":"pangolin","freeBytes":1,"ports":null}`},
		{"missing freeBytes", strings.Replace(validReport, `"freeBytes":0,`, "", 1)},
		{"null busy", strings.Replace(validReport, `"busy":false`, `"busy":null`, 1)},
		{"missing busy", strings.Replace(validReport, `,"busy":false`, "", 1)},
		{"unknown port field", strings.Replace(validReport, `"busy":false`, `"busy":false,"port2":443`, 1)},
		{"bad port number", strings.Replace(validReport, `"port":443`, `"port":65536`, 1)},
		{"zero port", strings.Replace(validReport, `"port":443`, `"port":0`, 1)},
		{"unknown protocol", strings.Replace(validReport, `"tcp"`, `"sctp"`, 1)},
		{"duplicate listener", strings.Replace(validReport, `"udp"`, `"tcp"`, 1)},
		{"duplicate member", strings.Replace(validReport, `"version":1`, `"version":1,"version":1`, 1)},
		{"bad project", strings.Replace(validReport, `"pangolin"`, `"a/b"`, 1)},
		{"future version", strings.Replace(validReport, `"version":1`, `"version":2`, 1)},
		{"negative free bytes", strings.Replace(validReport, `"freeBytes":0`, `"freeBytes":-1`, 1)},
		{"extra JSON", validReport + `{}`},
		{"oversize", strings.Repeat(" ", maxOutput+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := readReport([]byte(tc.js)); !errors.Is(err, ErrResponse) {
				t.Fatalf("want response error, got %v", err)
			}
		})
	}
	many := make([]string, maxPorts+1)
	for i := range many {
		many[i] = fmt.Sprintf(`{"protocol":"tcp","port":%d,"busy":false}`, i+1)
	}
	if _, err := readReport([]byte(fmt.Sprintf(`{"version":1,"project":"pangolin","freeBytes":0,"ports":[%s]}`, strings.Join(many, ",")))); !errors.Is(err, ErrResponse) {
		t.Fatalf("want port limit, got %v", err)
	}
}

func TestInvalidConfig(t *testing.T) {
	pair := testSigner(t)
	pin := ssh.FingerprintSHA256(pair.signer.PublicKey())
	key, err := ssh.MarshalPrivateKey(pair.key, "test key")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // Differentiate validation from cancellation without dialing.
	baseline := Config{Address: "127.0.0.1:22", User: "pabu", HostKeyFingerprint: pin, PrivateKey: pem.EncodeToMemory(key)}
	if _, err := Preflight(ctx, baseline); !errors.Is(err, context.Canceled) {
		t.Fatalf("valid config did not reach cancellation: %v", err)
	}
	for _, tc := range []struct {
		name string
		edit func(*Config)
	}{
		{"hostname", func(c *Config) { c.Address = "remote.example.test:22" }},
		{"no port", func(c *Config) { c.Address = "127.0.0.1" }},
		{"zero port", func(c *Config) { c.Address = "127.0.0.1:0" }},
		{"IPv4 mapping", func(c *Config) { c.Address = "[::ffff:127.0.0.1]:22" }},
		{"IPv6 zone", func(c *Config) { c.Address = "[fe80::a%lan]:22" }},
		{"unsafe network address", func(c *Config) { c.Address = "169.254.169.254:22" }},
		{"root", func(c *Config) { c.User = "root" }},
		{"invalid user", func(c *Config) { c.User = "helper\nuser" }},
		{"old digest syntax", func(c *Config) { c.HostKeyFingerprint = "MD5:00" }},
		{"bad digest", func(c *Config) { c.HostKeyFingerprint = "SHA256:" + strings.Repeat("?", 43) }},
		{"key too large", func(c *Config) { c.PrivateKey = make([]byte, maxPrivateKey+1) }},
		{"missing key", func(c *Config) { c.PrivateKey = nil }},
		{"unbounded timeout", func(c *Config) { c.Timeout = maxTimeout + time.Second }},
		{"negative timeout", func(c *Config) { c.Timeout = -time.Second }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := baseline
			tc.edit(&cfg)
			if _, err := Preflight(ctx, cfg); !errors.Is(err, ErrConfig) {
				t.Fatalf("want config error, got %v", err)
			}
		})
	}
}

func TestMalformedKeyStopsBeforeConnection(t *testing.T) {
	cfg, _, auth := fixtureServer(t, validReport, "", 0, false)
	cfg.PrivateKey = []byte("synthetic invalid key")
	if _, err := Preflight(t.Context(), cfg); !errors.Is(err, ErrConfig) {
		t.Fatalf("want config error, got %v", err)
	}
	if auth.Load() != 0 {
		t.Fatal("unexpected authentication attempt")
	}
}

func TestPreflightExecutesOneFixedCommand(t *testing.T) {
	cfg, observed, auth := fixtureServer(t, validReport, "not displayed", 0, false)
	report, err := Preflight(t.Context(), cfg)
	if err != nil || report.Project != "pangolin" {
		t.Fatalf("preflight: %+v %v", report, err)
	}
	if got := <-observed; got != Command {
		t.Fatalf("unexpected command %q", got)
	}
	if auth.Load() == 0 {
		t.Fatal("server never authenticated fixture key")
	}
}

func TestWrongHostKeyStopsBeforeAuthentication(t *testing.T) {
	cfg, _, auth := fixtureServer(t, validReport, "", 0, false)
	cfg.HostKeyFingerprint = ssh.FingerprintSHA256(testKey(t))
	if _, err := Preflight(t.Context(), cfg); !errors.Is(err, ErrHostKey) {
		t.Fatalf("want host key error, got %v", err)
	}
	if auth.Load() != 0 {
		t.Fatal("authentication attempted before pin verification")
	}
}

func TestInvalidPreflightResponsesAreBoundedAndRedacted(t *testing.T) {
	for _, tc := range []struct {
		name, stdout, stderr string
		exit                 uint32
		want                 error
	}{
		{"nonzero exit", validReport, "do-not-print-demo-token", 1, ErrSession},
		{"unexpected output", "do-not-print-demo-token", "", 0, ErrResponse},
		{"large stdout", strings.Repeat(" ", maxOutput+1), "", 0, ErrResponse},
		{"large stderr", validReport, strings.Repeat(" ", maxOutput+1), 0, ErrResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _, _ := fixtureServer(t, tc.stdout, tc.stderr, tc.exit, false)
			if _, err := Preflight(t.Context(), cfg); !errors.Is(err, tc.want) || strings.Contains(err.Error(), "do-not-print-demo-token") {
				t.Fatalf("unexpected error %v", err)
			}
		})
	}
}

func TestPreflightDeadlineCoversRemoteExecution(t *testing.T) {
	cfg, _, _ := fixtureServer(t, "", "", 0, true)
	cfg.Timeout = time.Second
	before := time.Now()
	if _, err := Preflight(t.Context(), cfg); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline, got %v", err)
	}
	if time.Since(before) > 4*time.Second {
		t.Fatal("did not unblock promptly")
	}
}

func TestPreflightCancellationInterruptsActiveSession(t *testing.T) {
	cfg, observed, _ := fixtureServer(t, "", "", 0, true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := Preflight(ctx, cfg); result <- err }()
	select {
	case <-observed:
		cancel()
	case <-time.After(3 * time.Second):
		t.Fatal("fixture command never started")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want canceled, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not close transport")
	}
}

func fixtureServer(t *testing.T, stdout, stderr string, status uint32, stall bool) (Config, <-chan string, *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("loopback listener: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	host := testSigner(t)
	client := testSigner(t)
	pemKey, err := ssh.MarshalPrivateKey(client.key, "test key")
	if err != nil {
		t.Fatal(err)
	}
	var authed atomic.Int32
	server := &ssh.ServerConfig{PublicKeyCallback: func(meta ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		authed.Add(1)
		if meta.User() != "pabu" || !bytes.Equal(k.Marshal(), client.signer.PublicKey().Marshal()) {
			return nil, errors.New("unexpected fixture identity")
		}
		return nil, nil
	}}
	server.AddHostKey(host.signer)
	commands := make(chan string, 1)
	done := make(chan struct{})
	t.Cleanup(func() {
		_ = l.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("loopback SSH fixture did not stop")
		}
	})
	go func() {
		defer close(done)
		// A client that rejects the host key may connect again to ask for
		// another kind of key, so keep accepting until one handshake works.
		var (
			raw      net.Conn
			conn     *ssh.ServerConn
			channels <-chan ssh.NewChannel
			global   <-chan *ssh.Request
		)
		for {
			var err error
			if raw, err = l.Accept(); err != nil {
				return
			}
			if err := raw.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
				_ = raw.Close()
				return
			}
			if conn, channels, global, err = ssh.NewServerConn(raw, server); err == nil {
				break
			}
			_ = raw.Close()
		}
		defer func() { _ = raw.Close() }()
		defer func() { _ = conn.Close() }()
		go ssh.DiscardRequests(global)
		for pending := range channels {
			if pending.ChannelType() != "session" {
				_ = pending.Reject(ssh.UnknownChannelType, "fixture expected a session")
				return
			}
			channel, requests, err := pending.Accept()
			if err != nil {
				return
			}
			defer func() { _ = channel.Close() }()
			for req := range requests {
				var payload struct{ Command string }
				if req.Type != "exec" || ssh.Unmarshal(req.Payload, &payload) != nil {
					_ = req.Reply(false, nil)
					return
				}
				if err := req.Reply(true, nil); err != nil {
					return
				}
				commands <- payload.Command
				if stall {
					_ = conn.Wait()
					return
				}
				if _, err := fmt.Fprint(channel, stdout); err != nil {
					return
				}
				if _, err := fmt.Fprint(channel.Stderr(), stderr); err != nil {
					return
				}
				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
				_ = channel.Close()
				_ = conn.Wait()
				return
			}
		}
	}()
	return Config{Address: l.Addr().String(), User: "pabu", HostKeyFingerprint: ssh.FingerprintSHA256(host.signer.PublicKey()), PrivateKey: pem.EncodeToMemory(pemKey), Timeout: 5 * time.Second}, commands, &authed
}

func testKey(t *testing.T) ssh.PublicKey { t.Helper(); return testSigner(t).signer.PublicKey() }

type signingFixture struct {
	signer ssh.Signer
	key    ed25519.PrivateKey
}

func testSigner(t *testing.T) signingFixture {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return signingFixture{signer: signer, key: key}
}
