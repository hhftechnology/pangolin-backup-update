// Package upstream compares enrolled service versions with their official stable releases. It never
// downloads, configures, or installs release artifacts.
package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	releaseAPI     = "https://api.github.com/repos/fosrl/pangolin/releases/latest"
	releasePage    = "https://github.com/fosrl/pangolin/releases/tag/"
	requestTimeout = 5 * time.Second
	maxReleaseBody = 1024 * 1024
	maxTagLength   = 63 // optional "v", three uint64 components, two dots
)

// Status describes the installed stable version relative to GitHub's latest
// stable release. It is not a compatibility or upgrade authorization result.
type Status string

const (
	Current              Status = "current"
	UpdateAvailable      Status = "update_available"
	MajorUpdateAvailable Status = "major_update_available"
	InstalledAhead       Status = "installed_ahead"
)

// Report contains display-safe values; ReleaseURL is derived from Tag, never
// taken from the upstream response.
type Report struct {
	Installed  string `json:"installed"`
	Latest     string `json:"latest"`
	Tag        string `json:"tag"`
	ReleaseURL string `json:"releaseURL"`
	Status     Status `json:"status"`
	SameMajor  bool   `json:"sameMajor,omitempty"`
}

var (
	ErrInvalidInstalled = errors.New("installed Pangolin version must be a stable numeric version")
	ErrReleaseNotFound  = errors.New("the official Pangolin stable release was not found")
	ErrRateLimited      = errors.New("GitHub rate-limited the upstream release check")
	ErrInvalidRelease   = errors.New("GitHub returned invalid stable Pangolin release metadata")
	ErrRequestFailed    = errors.New("could not read the official Pangolin release")
)

// HTTPError exposes only the status code. Untrusted response content is never
// included in errors or reports.
type HTTPError struct {
	StatusCode int
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("the upstream release check returned HTTP %d", e.StatusCode)
}

func newClient() *http.Client {
	return &http.Client{
		Timeout:       requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

var upstreamClient = newClient()

// Check looks up the single official public endpoint with no credentials.
// installed is an exact X.Y.Z or vX.Y.Z tag; mutable aliases (such as "latest")
// and prereleases must be resolved or reported separately by the caller.
func Check(ctx context.Context, installed string) (Report, error) {
	return check(ctx, upstreamClient, installed)
}

func check(ctx context.Context, client *http.Client, installed string) (report Report, resultErr error) {
	return checkOfficial(ctx, client, installed, releaseAPI, releasePage)
}

func checkOfficial(ctx context.Context, client *http.Client, installed, api, page string) (report Report, resultErr error) {
	_, ok := parseStable(installed)
	if !ok {
		return Report{}, ErrInvalidInstalled
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api, nil)
	if err != nil {
		return Report{}, ErrRequestFailed
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "pangolin-backup-update-restore")

	res, err := client.Do(req)
	if err != nil {
		return Report{}, requestError(ctx, err)
	}
	defer func() {
		if err := res.Body.Close(); err != nil && resultErr == nil {
			report, resultErr = Report{}, requestError(ctx, err)
		}
	}()

	switch {
	case res.StatusCode == http.StatusNotFound:
		return Report{}, ErrReleaseNotFound
	case res.StatusCode == http.StatusTooManyRequests:
		return Report{}, ErrRateLimited
	case res.StatusCode == http.StatusForbidden &&
		(res.Header.Get("X-RateLimit-Remaining") == "0" || res.Header.Get("Retry-After") != ""):
		return Report{}, ErrRateLimited
	case res.StatusCode < 200 || res.StatusCode >= 300:
		return Report{}, &HTTPError{StatusCode: res.StatusCode}
	}

	body, err := io.ReadAll(io.LimitReader(res.Body, maxReleaseBody+1))
	if err != nil {
		return Report{}, requestError(ctx, err)
	}
	if len(body) > maxReleaseBody {
		return Report{}, ErrInvalidRelease
	}
	var release struct {
		Tag        string `json:"tag_name"`
		Draft      *bool  `json:"draft"`
		Prerelease *bool  `json:"prerelease"`
	}
	if err := json.Unmarshal(body, &release); err != nil {
		return Report{}, ErrInvalidRelease
	}
	_, ok = parseStable(release.Tag)
	if !ok || release.Draft == nil || *release.Draft || release.Prerelease == nil || *release.Prerelease {
		return Report{}, ErrInvalidRelease
	}

	return compare(installed, release.Tag, page), nil
}

func compare(installed, tag, page string) Report {
	local, _ := parseStable(installed)
	remote, _ := parseStable(tag)
	// Check major version difference explicitly (R-12): Report.MajorUpdateAvailable
	// or Report.Status remains backwards-compatible while also marking major bumps.
	status := Current
	if remote[0] > local[0] {
		status = UpdateAvailable
	} else {
		for i, part := range local {
			if part < remote[i] {
				status = UpdateAvailable
				break
			}
			if part > remote[i] {
				status = InstalledAhead
				break
			}
		}
	}
	return Report{
		Installed:  strings.TrimPrefix(installed, "v"),
		Latest:     strings.TrimPrefix(tag, "v"),
		Tag:        tag,
		ReleaseURL: page + tag,
		Status:     status,
		SameMajor:  local[0] == remote[0] && status == UpdateAvailable,
	}
}

func requestError(ctx context.Context, err error) error {
	if cause := ctx.Err(); cause != nil {
		return fmt.Errorf("%w: %w", ErrRequestFailed, cause)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", ErrRequestFailed, context.DeadlineExceeded)
	}
	return ErrRequestFailed
}

// ValidInstalled reports whether an operator supplied an exact stable version.
func ValidInstalled(tag string) bool {
	_, ok := parseStable(tag)
	return ok
}

func parseStable(tag string) (version [3]uint64, ok bool) {
	if len(tag) > maxTagLength {
		return version, false
	}
	parts := strings.Split(strings.TrimPrefix(tag, "v"), ".")
	if len(parts) != len(version) {
		return version, false
	}
	for i, part := range parts {
		if len(part) == 0 || len(part) > 1 && part[0] == '0' {
			return version, false
		}
		for j := range len(part) {
			if part[j] < '0' || part[j] > '9' {
				return version, false
			}
		}
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return version, false
		}
		version[i] = n
	}
	return version, true
}
