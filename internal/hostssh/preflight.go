// Package hostssh reads a preflight report from a single enrolled host. It
// intentionally exposes no generic command execution or file transfer API.
package hostssh

import (
	"bytes"
	"context"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	// Command matches the exact approved helper bound to the host's enrolled key.
	Command       = "pabu-host-v1"
	maxOutput     = 32 << 10
	maxPrivateKey = 16 << 10
	maxPorts      = 64
	maxTimeout    = time.Minute
)

var (
	ErrConfig     = errors.New("invalid SSH preflight configuration")
	ErrConnection = errors.New("SSH connection or authentication failed")
	// ErrUnreachable is an ErrConnection where no TCP connection opened.
	ErrUnreachable = fmt.Errorf("%w: the SSH port could not be reached", ErrConnection)
	ErrHostKey     = errors.New("SSH server host key does not match the enrolled fingerprint")
	ErrSession     = errors.New("SSH preflight helper failed")
	ErrResponse    = errors.New("invalid SSH preflight report")
)

// Config must be populated using the enrolled host's server-side settings.
// Do not populate it directly from an untrusted HTTP request. PrivateKey is a
// mounted, per-host key, not an SSH agent, general-purpose key, or password.
type Config struct {
	Address            string // A numeric IPv4 or bracketed IPv6 address with port.
	User               string
	HostKeyFingerprint string        // Exact OpenSSH SHA256: fingerprint.
	PrivateKey         []byte        `json:"-"`
	Timeout            time.Duration // Covers connect, authentication, exec and output.
}

type Listener struct {
	Protocol string `json:"protocol"`
	Port     uint16 `json:"port"`
	Busy     bool   `json:"busy"`
	State    string `json:"state,omitempty"`
}

type Report struct {
	Version   uint8      `json:"version"`
	Project   string     `json:"project"`
	FreeBytes uint64     `json:"freeBytes"`
	Ports     []Listener `json:"ports"`
}

// Preflight sends only the read-only command. It returns bounded and validated
// structured output. Server stderr and transport diagnostics are deliberately
// not included in the error (they can contain secrets or untrusted text).
func Preflight(ctx context.Context, cfg Config) (Report, error) {
	out, err := run(ctx, cfg, Command)
	if err != nil {
		return Report{}, err
	}
	return readReport(out)
}

// run opens a connection pinned to cfg's host key, runs one fixed command and
// returns its bounded standard output.
func run(ctx context.Context, cfg Config, command string) ([]byte, error) {
	address, err := netip.ParseAddrPort(cfg.Address)
	if err != nil || address.Port() == 0 || address.Addr().Zone() != "" ||
		address.Addr().Is4In6() || address.Addr().IsUnspecified() || address.Addr().IsLinkLocalUnicast() ||
		address.Addr().IsMulticast() || !ValidUser(cfg.User) || !ValidFingerprint(cfg.HostKeyFingerprint) ||
		len(cfg.PrivateKey) == 0 || len(cfg.PrivateKey) > maxPrivateKey ||
		cfg.Timeout < 0 || cfg.Timeout > maxTimeout {
		return nil, ErrConfig
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	signer, err := ssh.ParsePrivateKey(cfg.PrivateKey)
	if err != nil {
		return nil, ErrConfig
	}
	var dialer net.Dialer
	deadline, _ := ctx.Deadline() // WithTimeout always establishes a deadline.
	var stops []func() bool
	defer func() {
		for _, stop := range stops {
			stop()
		}
	}()
	reached := false
	dial := func() (net.Conn, error) {
		raw, err := dialer.DialContext(ctx, "tcp", address.String())
		if err != nil {
			return nil, err
		}
		reached = true
		stops = append(stops, context.AfterFunc(ctx, func() { _ = raw.Close() }))
		if err := raw.SetDeadline(deadline); err != nil {
			_ = raw.Close()
			return nil, err
		}
		return raw, nil
	}
	secure := ssh.SupportedAlgorithms()
	clientConfig := ssh.ClientConfig{
		Config: ssh.Config{KeyExchanges: secure.KeyExchanges, Ciphers: secure.Ciphers, MACs: secure.MACs},
		User:   cfg.User,
		Auth:   []ssh.AuthMethod{ssh.PublicKeys(signer)},
	}
	raw, client, err := Handshake(dial, address.String(), clientConfig, cfg.HostKeyFingerprint)
	if err != nil {
		if errors.Is(err, ErrHostKey) {
			return nil, ErrHostKey
		}
		if !reached {
			// No TCP connection opened: a timeout here is still a port the
			// controller can't reach, so keep both answers.
			if err := resultError(ctx, err, ErrUnreachable); !errors.Is(err, ErrUnreachable) {
				return nil, errors.Join(ErrUnreachable, err)
			}
			return nil, ErrUnreachable
		}
		return nil, resultError(ctx, err, ErrConnection)
	}
	defer func() { _ = client.Close() }()
	session, err := client.NewSession()
	if err != nil {
		return nil, resultError(ctx, err, ErrSession)
	}
	// No deferred graceful channel shutdown: closing the owning transport
	// closes the session on every path, including timeout and output overflow.

	var out bytes.Buffer
	var used atomic.Int64
	var overflow atomic.Bool
	abort := func() { overflow.Store(true); _ = raw.Close() }
	session.Stdout = &boundedOutput{dst: &out, abort: abort, used: &used}
	session.Stderr = &boundedOutput{abort: abort, used: &used}
	err = session.Run(command)
	if overflow.Load() {
		return nil, ErrResponse
	}
	if err != nil {
		return nil, resultError(ctx, err, ErrSession)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func resultError(ctx context.Context, cause, kind error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// SSH channel teardown can drop the socket timeout while the
	// context's timer goroutine has not yet delivered cancellation.
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	if errors.Is(cause, os.ErrDeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return kind
}

type boundedOutput struct {
	dst   *bytes.Buffer
	abort func()
	used  *atomic.Int64
}

func (w *boundedOutput) Write(p []byte) (int, error) {
	n := len(p)
	for {
		cur := w.used.Load()
		if int64(n) > maxOutput-cur {
			// Accept up to maxOutput on overflow? No, abort on overflow; wait until
			// CAS vs non-CAS: original Write failed if len(p) > maxOutput - w.used.
			w.abort()
			return 0, ErrResponse
		}
		if w.used.CompareAndSwap(cur, cur+int64(n)) {
			break
		}
	}
	if w.dst == nil {
		return n, nil
	}
	return w.dst.Write(p)
}

func readReport(input []byte) (Report, error) {
	if len(input) > maxOutput {
		return Report{}, ErrResponse
	}
	// Pointers distinguish required zero values from missing or null members.
	var wire struct {
		Version   *uint8  `json:"version"`
		Project   *string `json:"project"`
		FreeBytes *uint64 `json:"freeBytes"`
		Ports     *[]struct {
			Protocol *string `json:"protocol"`
			Port     *uint16 `json:"port"`
			Busy     *bool   `json:"busy"`
			State    string  `json:"state,omitempty"`
		} `json:"ports"`
	}
	// The Go 1.27 v2 decoder defaults reject duplicate names, invalid UTF-8,
	// trailing values and case mismatches. Also refuse unknown members.
	if err := json.Unmarshal(input, &wire, json.RejectUnknownMembers(true)); err != nil ||
		wire.Version == nil || *wire.Version != 1 || wire.Project == nil || !project(*wire.Project) ||
		wire.FreeBytes == nil || wire.Ports == nil || len(*wire.Ports) > maxPorts {
		return Report{}, ErrResponse
	}
	report := Report{Version: *wire.Version, Project: *wire.Project, FreeBytes: *wire.FreeBytes, Ports: make([]Listener, 0, len(*wire.Ports))}
	seen := make(map[Listener]bool, len(*wire.Ports))
	for _, p := range *wire.Ports {
		if p.Protocol == nil || (*p.Protocol != "tcp" && *p.Protocol != "udp") || p.Port == nil || *p.Port == 0 || p.Busy == nil {
			return Report{}, ErrResponse
		}
		id := Listener{Protocol: *p.Protocol, Port: *p.Port}
		if seen[id] {
			return Report{}, ErrResponse
		}
		seen[id] = true
		id.Busy = *p.Busy
		id.State = p.State
		if p.State != "" && p.State != "listener_seen" && p.State != "no_listener_seen" && p.State != "unknown_forwarding" {
			return Report{}, ErrResponse
		}
		report.Ports = append(report.Ports, id)
	}
	return report, nil
}

// ValidUser requires a dedicated, unprivileged Linux user name.
func ValidUser(s string) bool {
	return len(s) > 0 && len(s) <= 32 && s != "root" &&
		(s[0] == '_' || (s[0] >= 'a' && s[0] <= 'z')) && project(s)
}

func project(s string) bool {
	if len(s) == 0 || len(s) > 63 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		valid := c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-'
		if !valid {
			return false
		}
	}
	return true
}

// ValidFingerprint checks the canonical OpenSSH SHA256 fingerprint format.
func ValidFingerprint(s string) bool {
	const prefix = "SHA256:"
	encoded, have := strings.CutPrefix(s, prefix)
	if !have || len(encoded) != 43 {
		return false
	}
	digest, err := base64.RawStdEncoding.Strict().DecodeString(encoded)
	return err == nil && len(digest) == 32
}
