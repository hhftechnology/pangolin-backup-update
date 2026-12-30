package hostssh

import (
	"context"
	"errors"
	"regexp"
	"strings"
)

// HelperVersionCommand asks the restricted helper for the release it was
// built from. It changes nothing on the host. The sudo rule the installer
// writes allows exactly "pabu-host root *".
const HelperVersionCommand = "sudo -n /usr/local/libexec/pabu-host root version"

// ErrNoHelperVersion means the helper ran but did not report a release, as a
// helper from before v1.1.0 does.
var ErrNoHelperVersion = errors.New("the pabu-host helper did not report its release")

var helperVersion = regexp.MustCompile(`^(?:v[0-9]+\.[0-9]+\.[0-9]+|dev-[A-Za-z0-9.-]{1,64}|ci-[0-9a-f]{12}|dev)$`)

// HelperVersion connects with the pinned host key and the enrolled key, and
// returns the release of the pabu-host helper on that host.
func HelperVersion(ctx context.Context, cfg Config) (string, error) {
	out, err := run(ctx, cfg, HelperVersionCommand)
	if errors.Is(err, ErrSession) {
		return "", ErrNoHelperVersion
	}
	if err != nil {
		return "", err
	}
	version := strings.TrimSuffix(string(out), "\n")
	if !helperVersion.MatchString(version) {
		return "", ErrNoHelperVersion
	}
	return version, nil
}
