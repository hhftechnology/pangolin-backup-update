// Package notices delivers a small allowlisted audit projection to an
// explicitly configured receiver without leaking controller internals (M-11, M-12, R-11, R-14).
package notices

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

type Store interface {
	EnrollWebhook(context.Context, string) error
	TakeWebhookNotice(context.Context, string) (*state.Entry, error)
	ConfirmWebhookNotice(context.Context, string, int64) error
	ReadWebhookStatus(context.Context, string) (state.WebhookStatus, error)
}

type OutboxStore interface {
	TakeWebhookBatch(context.Context, string, int64, int) ([]state.WebhookOutboxItem, error)
	ConfirmWebhookOutbox(context.Context, string, int64) error
	RetryWebhookOutbox(context.Context, string, int64, int64, int) error
}

type attemptStore interface {
	ReadWebhookAttempts(context.Context, string) ([]state.WebhookAttempt, error)
}

var _ attemptStore = (*state.Store)(nil)

type Options struct {
	Endpoint     string
	EndpointFile string
	Address      string
	Secret       string
	SecretFile   string
	Preset       string // standard|slack|discord|ntfy|healthchecks
	AllowDNS     bool   // Resolve host at send time rejecting non-public IPs when Address==""
	EgressProxy  string // Rejected: webhook connections must be direct.
}

type Webhook struct {
	endpoint, receiver string
	secret             []byte
	preset             string
	client             *http.Client
	store              Store
}

var label = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var path = regexp.MustCompile(`^/[A-Za-z0-9._/-]{0,239}$`)

func endpointHost(raw string) (string, error) {
	bad := errors.New("notification receiver must be an exact HTTPS DNS hostname and path on port 443")
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 512 || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		u.RawPath != "" || u.Opaque != "" || u.Port() != "" && u.Port() != "443" || !path.MatchString(u.Path) || strings.Contains(u.Path, "..") || strings.Contains(u.Path, "//") {
		return "", bad
	}
	host := u.Hostname()
	if len(host) > 253 || !strings.Contains(host, ".") {
		return "", bad
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return "", bad
	}
	for _, part := range strings.Split(host, ".") {
		if !label.MatchString(part) {
			return "", bad
		}
	}
	if u.Host != host && u.Host != host+":443" {
		return "", bad
	}
	return host, nil
}

var nonPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/128"), netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fec0::/10"), netip.MustParsePrefix("ff00::/8"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicIPv4(s string) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(s)
	if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return netip.Addr{}, false
	}
	for _, prefix := range nonPublic {
		if prefix.Contains(ip) {
			return netip.Addr{}, false
		}
	}
	return ip, true
}

func publicIP(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Is4In6() || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, prefix := range nonPublic {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func ReadSecretFile(path string, maxBytes int64) (string, error) {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) || clean != path || controlChar(clean) {
		return "", errors.New("secret file path must be an absolute clean path")
	}
	info, err := os.Lstat(clean)
	if err != nil || !validSecretFile(info, maxBytes) {
		return "", errors.New("secret file must be a bounded regular 0600/0400 file")
	}
	f, err := os.Open(clean)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !validSecretFile(opened, maxBytes) || info.Size() != opened.Size() {
		return "", errors.New("secret file changed during open")
	}
	// Read only from the verified file, even if the path is replaced.
	raw, err := io.ReadAll(io.LimitReader(f, opened.Size()))
	if err != nil {
		return "", fmt.Errorf("read verified secret file: %w", err)
	}
	// A short read or more bytes than the checked size indicate a changing file.
	var extra [1]byte
	_, tailErr := io.ReadFull(f, extra[:])
	if int64(len(raw)) != opened.Size() || tailErr != io.EOF {
		return "", errors.New("secret file size changed during read")
	}
	after, err := f.Stat()
	if err != nil || after.Size() != opened.Size() || after.Mode() != opened.Mode() || !after.ModTime().Equal(opened.ModTime()) {
		return "", errors.New("secret file changed during read")
	}
	return strings.TrimSpace(string(raw)), nil
}

func validSecretFile(info os.FileInfo, maxBytes int64) bool {
	return info.Mode().IsRegular() && (info.Mode().Perm() == 0600 || info.Mode().Perm() == 0400) &&
		info.Size() > 0 && info.Size() <= maxBytes
}

func controlChar(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func Configure(ctx context.Context, endpoint, address string, store Store) (*Webhook, error) {
	return ConfigureWithOptions(ctx, Options{Endpoint: endpoint, Address: address}, store)
}

// ValidateOptions checks receiver settings exactly as ConfigureWithOptions
// does, without enrolling the receiver or sending anything.
func ValidateOptions(opts Options) error {
	_, err := prepareWebhook(opts)
	return err
}

func ConfigureWithOptions(ctx context.Context, opts Options, store Store) (*Webhook, error) {
	if store == nil {
		return nil, errors.New("notification delivery requires durable state")
	}
	w, err := prepareWebhook(opts)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, store.EnrollWebhook(ctx, "")
	}
	w.store = store
	if err := store.EnrollWebhook(ctx, w.receiver); err != nil {
		return nil, err
	}
	return w, nil
}

// prepareWebhook returns nil, nil when no receiver is configured.
func prepareWebhook(opts Options) (*Webhook, error) {
	endpoint := strings.TrimSpace(opts.Endpoint)
	if opts.EndpointFile != "" {
		if endpoint != "" {
			return nil, errors.New("set either PABU_NOTIFICATION_HTTPS_URL or PABU_NOTIFICATION_HTTPS_URL_FILE, not both")
		}
		var err error
		endpoint, err = ReadSecretFile(opts.EndpointFile, 1024)
		if err != nil {
			return nil, fmt.Errorf("read PABU_NOTIFICATION_HTTPS_URL_FILE: %w", err)
		}
	}
	if endpoint == "" && opts.Address == "" {
		return nil, nil
	}
	if strings.TrimSpace(opts.EgressProxy) != "" {
		return nil, errors.New("PABU_EGRESS_PROXY is not supported for notifications; a direct HTTPS connection is required")
	}
	host, err := endpointHost(endpoint)
	if err != nil {
		return nil, err
	}
	preset, err := normalizePreset(opts.Preset)
	if err != nil {
		return nil, err
	}
	secret := strings.TrimSpace(opts.Secret)
	if opts.SecretFile != "" {
		if secret != "" {
			return nil, errors.New("set either notification secret or PABU_NOTIFICATION_SECRET_FILE, not both")
		}
		secret, err = ReadSecretFile(opts.SecretFile, 1024)
		if err != nil {
			return nil, fmt.Errorf("read PABU_NOTIFICATION_SECRET_FILE: %w", err)
		}
		if len(secret) < 16 {
			return nil, errors.New("PABU_NOTIFICATION_SECRET_FILE must contain at least 16 bytes")
		}
	}
	var client *http.Client
	receiverSeed := endpoint
	if opts.Address != "" {
		ip, ok := publicIPv4(opts.Address)
		if !ok {
			ipAddr, parseErr := netip.ParseAddr(opts.Address)
			if parseErr != nil || !publicIP(ipAddr) {
				return nil, errors.New("notification receiver requires a pinned public IPv4 or IPv6 literal")
			}
			ip = ipAddr
		}
		receiverSeed += "\x00" + ip.String()
		client = pinnedClient(host, net.JoinHostPort(ip.String(), "443"), nil)
	} else {
		if !opts.AllowDNS {
			return nil, errors.New("notification receiver requires a pinned public IP (PABU_NOTIFICATION_PINNED_IP) unless PABU_NOTIFICATION_ALLOW_DNS=1")
		}
		receiverSeed += "\x00dns"
		client = dnsValidatedClient(host, nil)
	}
	sha := sha256.Sum256([]byte(receiverSeed))
	w := &Webhook{
		endpoint: endpoint,
		receiver: hex.EncodeToString(sha[:]),
		secret:   []byte(secret),
		preset:   preset,
		client:   client,
	}
	return w, nil
}

// Status reports only the durable state for this configured receiver. It does
// not poll its URL or expose its endpoint, address, or internal identity.
func (w *Webhook) Status(ctx context.Context) (state.WebhookStatus, error) {
	if w == nil {
		return state.WebhookStatus{Outcome: "off"}, nil
	}
	return w.store.ReadWebhookStatus(ctx, w.receiver)
}

// RecentAttempts exposes the current receiver's redacted, bounded history.
func (w *Webhook) RecentAttempts(ctx context.Context) ([]state.WebhookAttempt, error) {
	if w == nil {
		return nil, nil
	}
	store, ok := w.store.(attemptStore)
	if !ok {
		return nil, nil
	}
	return store.ReadWebhookAttempts(ctx, w.receiver)
}

func pinnedClient(host, address string, roots *tls.Config) *http.Client {
	if roots == nil {
		roots = &tls.Config{MinVersion: tls.VersionTLS12}
	} else {
		roots = roots.Clone()
	}
	roots.ServerName = host
	hosts := net.JoinHostPort(host, "443")
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{
		TLSClientConfig:        roots,
		TLSHandshakeTimeout:    3 * time.Second,
		ResponseHeaderTimeout:  4 * time.Second,
		MaxResponseHeaderBytes: 4096,
		DisableKeepAlives:      true,
		DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
			if network != "tcp" || target != hosts {
				return nil, errors.New("unapproved notification transport target")
			}
			netFamily := "tcp4"
			if hostPart, _, err := net.SplitHostPort(address); err == nil {
				if addr, parseErr := netip.ParseAddr(hostPart); parseErr == nil && addr.Is6() {
					netFamily = "tcp6"
				}
			}
			return dialer.DialContext(ctx, netFamily, address)
		},
	}
	return &http.Client{Transport: transport, Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func dnsValidatedClient(host string, roots *tls.Config) *http.Client {
	if roots == nil {
		roots = &tls.Config{MinVersion: tls.VersionTLS12}
	} else {
		roots = roots.Clone()
	}
	roots.ServerName = host
	expectedTarget := net.JoinHostPort(host, "443")
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{
		TLSClientConfig:        roots,
		TLSHandshakeTimeout:    3 * time.Second,
		ResponseHeaderTimeout:  4 * time.Second,
		MaxResponseHeaderBytes: 4096,
		DisableKeepAlives:      true,
		DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
			if network != "tcp" || target != expectedTarget {
				return nil, errors.New("unapproved notification transport target")
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, errors.New("notification receiver DNS resolution failed")
			}
			for _, ip := range ips {
				if publicIP(ip) {
					return dialer.DialContext(ctx, "tcp", netip.AddrPortFrom(ip, 443).String())
				}
			}
			return nil, errors.New("notification receiver DNS resolved only non-public addresses")
		},
	}
	return &http.Client{Transport: transport, Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// SendTest dispatches a signed synthetic test notification on explicit operator request (M-12).
func (w *Webhook) SendTest(ctx context.Context) state.WebhookStatus {
	if w == nil {
		return state.WebhookStatus{Outcome: "off"}
	}
	now := time.Now().UTC()
	entry := state.Entry{
		ID:      0,
		At:      now.Format(time.RFC3339Nano),
		Action:  "webhook_test",
		Subject: "manual-test",
	}
	if err := w.sendAt(ctx, entry, now); err != nil {
		return state.WebhookStatus{Outcome: "unconfirmed", Event: "webhook_test", EventAt: entry.At}
	}
	return state.WebhookStatus{Outcome: "delivered", Event: "webhook_test", EventAt: entry.At}
}

func (w *Webhook) take(ctx context.Context) error {
	now := time.Now()
	if outbox, ok := w.store.(OutboxStore); ok {
		// An outbox store never falls back to the cursor-only path, even on an
		// empty batch: an event recorded after the batch query has a pending
		// outbox row, and reserving it by cursor would send it twice. The batch
		// query already catches up audit rows that have no outbox row.
		batch, err := outbox.TakeWebhookBatch(ctx, w.receiver, now.Unix(), 10)
		if err != nil {
			return err
		}
		for _, item := range batch {
			if err := w.sendAt(ctx, item.Entry, now); err != nil {
				backoff := min(time.Duration(1<<min(item.Attempts, 5))*time.Minute, 30*time.Minute)
				slog.Warn("configured webhook delivery was not confirmed; will retry with backoff", "attempts", item.Attempts)
				retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
				_ = outbox.RetryWebhookOutbox(retryCtx, w.receiver, item.ID, now.Add(backoff).Unix(), 5)
				cancel()
				continue
			}
			doneCtx, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			confirmErr := outbox.ConfirmWebhookOutbox(doneCtx, w.receiver, item.ID)
			done()
			if confirmErr != nil {
				return confirmErr
			}
		}
		return nil
	}
	reserve, cancel := context.WithTimeout(ctx, 2*time.Second)
	entry, err := w.store.TakeWebhookNotice(reserve, w.receiver)
	cancel()
	if err != nil || entry == nil {
		return err
	}
	if err := w.send(ctx, *entry); err != nil {
		slog.Warn("configured webhook delivery was not confirmed; will not retry")
		return nil
	}
	finish, done := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer done()
	return w.store.ConfirmWebhookNotice(finish, w.receiver, entry.ID)
}

func (w *Webhook) encodePayload(entry state.Entry) ([]byte, error) {
	// Audit subjects are local operator context, not notification payloads.
	// The text comes from fixed tables; only allowlisted codes (a failed
	// backup's reason, an update's final state, a move's outcome) are read
	// from the subject, and only the backup reason is sent as "reason".
	n := describe(entry)
	reason := ""
	if entry.Action == "backup_unconfirmed" || entry.Action == "scheduled_backup_unconfirmed" {
		reason = n.Outcome
	}
	entry.Subject = reason
	summary := n.text(entry.Action, entry.At)
	type details struct {
		Title   string `json:"title"`
		Result  string `json:"result,omitempty"`
		Outcome string `json:"outcome,omitempty"`
		Detail  string `json:"detail,omitempty"`
		Next    string `json:"nextStep"`
	}
	d := details{Title: n.Title, Result: n.Result, Detail: n.Detail, Next: n.Next}
	if reason == "" {
		d.Outcome = n.Outcome
	}
	switch w.preset {
	case "slack":
		return json.Marshal(struct {
			Text    string      `json:"text"`
			Event   state.Entry `json:"event"`
			Details details     `json:"details"`
		}{Text: summary, Event: entry, Details: d})
	case "discord":
		return json.Marshal(struct {
			Content string      `json:"content"`
			Event   state.Entry `json:"event"`
			Details details     `json:"details"`
		}{Content: summary, Event: entry, Details: d})
	case "ntfy":
		return json.Marshal(struct {
			Topic   string `json:"topic,omitempty"`
			Title   string `json:"title"`
			Message string `json:"message"`
			Action  string `json:"action"`
			Reason  string `json:"reason,omitempty"`
			Result  string `json:"result,omitempty"`
			Outcome string `json:"outcome,omitempty"`
			At      string `json:"at"`
		}{Title: "Pangolin Backup", Message: summary, Action: entry.Action, Reason: reason, Result: n.Result, Outcome: d.Outcome, At: entry.At})
	case "healthchecks":
		return json.Marshal(struct {
			Status  string `json:"status"`
			Action  string `json:"action"`
			Reason  string `json:"reason,omitempty"`
			Result  string `json:"result,omitempty"`
			Outcome string `json:"outcome,omitempty"`
			At      string `json:"at"`
		}{Status: entry.Action, Action: entry.Action, Reason: reason, Result: n.Result, Outcome: d.Outcome, At: entry.At})
	default:
		return json.Marshal(struct {
			state.Entry
			Details details `json:"details"`
		}{entry, d})
	}
}

func (w *Webhook) send(ctx context.Context, entry state.Entry) error {
	return w.sendAt(ctx, entry, time.Now())
}

func (w *Webhook) sendAt(ctx context.Context, entry state.Entry, now time.Time) error {
	body, err := w.encodePayload(entry)
	if err != nil {
		return errors.New("could not encode notification")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("could not construct notification")
	}
	req.Header.Set("Content-Type", "application/json")
	if len(w.secret) > 0 {
		ts := strconv.FormatInt(now.Unix(), 10)
		mac := hmac.New(sha256.New, w.secret)
		mac.Write([]byte(ts))
		mac.Write([]byte{'.'})
		mac.Write(body)
		req.Header.Set("X-PABU-Timestamp", ts)
		req.Header.Set("X-PABU-Signature", "v1="+hex.EncodeToString(mac.Sum(nil)))
	}
	res, err := w.client.Do(req)
	if err != nil {
		return errors.New("notification transport failed")
	}
	status := res.StatusCode
	if err := res.Body.Close(); err != nil || status < 200 || status >= 300 {
		return errors.New("notification delivery was not acknowledged")
	}
	return nil
}

func (w *Webhook) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := w.take(ctx); err != nil {
				slog.Warn("could not record webhook delivery state")
			}
		}
	}
}
