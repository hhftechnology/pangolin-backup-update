package migration

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxMarkerBytes = 256 << 10

var hostnameLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var markerPath = regexp.MustCompile(`^/[A-Za-z0-9_./-]{1,254}$`)

type StagedHTTPSCheck struct {
	Hostname string
	Endpoint netip.AddrPort
	Path     string
	SHA256   string
	Roots    *x509.CertPool
}

func validStagedAuthority(hostname string, endpoint netip.AddrPort) bool {
	ip := endpoint.Addr()
	if !ip.Is4() || (!ip.IsGlobalUnicast() && !ip.IsLoopback()) || endpoint.Port() == 0 ||
		len(hostname) > 253 || !strings.Contains(hostname, ".") {
		return false
	}
	if _, err := netip.ParseAddr(hostname); err == nil {
		return false
	}
	for _, label := range strings.Split(hostname, ".") {
		if !hostnameLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func (c StagedHTTPSCheck) valid() bool {
	if !validStagedAuthority(c.Hostname, c.Endpoint) || !markerPath.MatchString(c.Path) || !validateDigest(c.SHA256) {
		return false
	}
	for _, part := range strings.Split(c.Path[1:], "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// VerifyStagedHTTPS checks one operator-selected, read-only route at a staged
// IPv4 endpoint with the unchanged hostname. It does not resolve that hostname,
// send credentials, follow redirects, change DNS, or authorize a cutover.
func VerifyStagedHTTPS(ctx context.Context, check StagedHTTPSCheck) (resultErr error) {
	if !check.valid() {
		return errors.New("expected an exact lowercase DNS name, literal IPv4 endpoint, marker path, and lowercase SHA-256")
	}
	client, target := stagedHTTPSClient(check.Hostname, check.Endpoint, check.Roots)
	defer client.CloseIdleConnections()
	target.Path = check.Path
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return errors.New("could not prepare the staged HTTPS request")
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("could not verify staged HTTPS with the configured hostname and trust roots: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, response.Body.Close()) }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("staged marker returned HTTP %d; expected 200 without redirects", response.StatusCode)
	}
	if coding := response.Header.Get("Content-Encoding"); coding != "" && coding != "identity" {
		return errors.New("staged marker response must use identity encoding")
	}
	sum := sha256.New()
	n, err := io.Copy(sum, io.LimitReader(response.Body, maxMarkerBytes+1))
	if err != nil {
		return fmt.Errorf("could not read the staged marker: %w", err)
	}
	if n == 0 || n > maxMarkerBytes || hex.EncodeToString(sum.Sum(nil)) != check.SHA256 {
		return errors.New("staged marker did not match the expected bounded response")
	}
	return nil
}

func stagedHTTPSClient(hostname string, endpoint netip.AddrPort, roots *x509.CertPool) (*http.Client, url.URL) {
	port := strconv.Itoa(int(endpoint.Port()))
	authority := net.JoinHostPort(hostname, port)
	target := url.URL{Scheme: "https", Host: authority}
	if endpoint.Port() == 443 {
		target.Host = hostname
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" || address != authority {
				return nil, errors.New("unexpected staged HTTPS dial address")
			}
			return dialer.DialContext(ctx, network, endpoint.String())
		},
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: hostname,
		},
		TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 4 * time.Second,
		MaxResponseHeaderBytes: 16 << 10, DisableCompression: true, DisableKeepAlives: true,
	}
	client := &http.Client{
		Transport: transport, Timeout: 8 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	return client, target
}
