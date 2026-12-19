package migration

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

const maxPangolinProbeBody = 16 << 10

// ProbeStagedPangolin confirms that the explicitly selected staging endpoint
// answers using the unchanged hostname and is not exposing initial setup.
// It does not authenticate a user, assert route readiness, or change anything.
func ProbeStagedPangolin(ctx context.Context, hostname string, endpoint netip.AddrPort, roots *x509.CertPool) error {
	if !validStagedAuthority(hostname, endpoint) {
		return errors.New("expected an exact lowercase DNS name and literal IPv4 endpoint")
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	client, base := stagedHTTPSClient(hostname, endpoint, roots)
	defer client.CloseIdleConnections()
	var health struct {
		Message string `json:"message"`
	}
	if err := readPangolinProbe(ctx, client, base, "/api/v1/", &health); err != nil {
		return fmt.Errorf("check Pangolin health: %w", err)
	}
	if health.Message != "Healthy" {
		return errors.New("the staged Pangolin API did not report Healthy")
	}
	var setup struct {
		Success bool `json:"success"`
		Data    struct {
			Complete bool `json:"complete"`
		} `json:"data"`
	}
	if err := readPangolinProbe(ctx, client, base, "/api/v1/auth/initial-setup-complete", &setup); err != nil {
		return fmt.Errorf("check Pangolin setup status: %w", err)
	}
	if !setup.Success || !setup.Data.Complete {
		return errors.New("the staged Pangolin API did not confirm completed setup")
	}
	return nil
}

func readPangolinProbe(ctx context.Context, client *http.Client, target url.URL, path string, out any) (resultErr error) {
	target.Path = path
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return errors.New("could not prepare the staged Pangolin request")
	}
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("could not establish trusted staged HTTPS: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, response.Body.Close()) }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("staged Pangolin returned HTTP %d; expected 200 without redirects", response.StatusCode)
	}
	if coding := response.Header.Get("Content-Encoding"); coding != "" && coding != "identity" {
		return errors.New("staged Pangolin response must use identity encoding")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxPangolinProbeBody+1))
	if err != nil || len(body) > maxPangolinProbeBody || json.Unmarshal(body, out) != nil {
		return errors.New("staged Pangolin did not return a valid bounded JSON response")
	}
	return nil
}
