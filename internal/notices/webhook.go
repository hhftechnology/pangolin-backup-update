// Package notices delivers a small allowlisted audit projection to an
// explicitly configured receiver without relying on DNS or proxies.
package notices

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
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

type Webhook struct {
	endpoint, receiver string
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

func Configure(ctx context.Context, endpoint, address string, store Store) (*Webhook, error) {
	if store == nil {
		return nil, errors.New("notification delivery requires durable state")
	}
	if endpoint == "" && address == "" {
		return nil, store.EnrollWebhook(ctx, "")
	}
	host, err := endpointHost(endpoint)
	if err != nil {
		return nil, err
	}
	ip, ok := publicIPv4(address)
	if !ok {
		return nil, errors.New("notification receiver requires a pinned public IPv4 literal")
	}
	sha := sha256.Sum256([]byte(endpoint + "\x00" + ip.String()))
	w := &Webhook{endpoint: endpoint, receiver: hex.EncodeToString(sha[:]), client: pinnedClient(host, net.JoinHostPort(ip.String(), "443"), nil), store: store}
	if err := store.EnrollWebhook(ctx, w.receiver); err != nil {
		return nil, err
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

func pinnedClient(host, address string, roots *tls.Config) *http.Client {
	if roots == nil {
		roots = &tls.Config{MinVersion: tls.VersionTLS12}
	} else {
		roots = roots.Clone()
	}
	roots.ServerName = host
	hosts := net.JoinHostPort(host, "443")
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{TLSClientConfig: roots, TLSHandshakeTimeout: 3 * time.Second,
		ResponseHeaderTimeout: 4 * time.Second, MaxResponseHeaderBytes: 4096, DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
			if network != "tcp" || target != hosts {
				return nil, errors.New("unapproved notification transport target")
			}
			return dialer.DialContext(ctx, "tcp4", address)
		},
	}
	return &http.Client{Transport: transport, Timeout: 7 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (w *Webhook) take(ctx context.Context) error {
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

func (w *Webhook) send(ctx context.Context, entry state.Entry) error {
	body, err := json.Marshal(entry)
	if err != nil {
		return errors.New("could not encode notification")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("could not construct notification")
	}
	req.Header.Set("Content-Type", "application/json")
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
