package rescueboot

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/backup"
)

type NewtFixtureCredential struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

var newtIDPattern = regexp.MustCompile(`^[a-z0-9]{1,64}$`)
var newtSecretPattern = regexp.MustCompile(`^[a-z0-9]{16,128}$`)

func (c NewtFixtureCredential) valid() bool {
	return newtIDPattern.MatchString(c.ID) && newtSecretPattern.MatchString(c.Secret)
}

type composeCall func(context.Context, time.Duration, io.Reader, ...string) ([]byte, error)

// rehearseNewt tests an existing raw route against an isolated, generated
// witness. It never takes a user URL or sends credentials to an external host.
func rehearseNewt(ctx context.Context, compose composeCall, credential NewtFixtureCredential, ca []byte, marker string, whileConnected func(context.Context) error) error {
	origin := "http://" + backup.RescueMarkerAddress + ":" + backup.RescueMarkerPort + backup.RescueMarkerPath
	routed := "http://gerbil:" + backup.RescueTunnelPort + backup.RescueMarkerPath
	request := func(ctx context.Context, service, endpoint string) ([]byte, error) {
		return compose(ctx, 6*time.Second, nil, "exec", "-T", service, "curl", "-qfsS",
			"--max-time", "2", "--max-filesize", "1024", "--noproxy", "*", endpoint)
	}
	want := []byte(marker)
	if err := awaitNewtMarker(ctx, want, func(ctx context.Context) ([]byte, error) {
		return request(ctx, "origin-proof", origin)
	}); err != nil {
		return errors.New("the private marker origin did not start")
	}
	if response, err := request(ctx, "pangolin", origin); err == nil || len(response) != 0 {
		return errors.New("the private marker origin was reachable outside its dedicated network")
	}
	if response, err := request(ctx, "pangolin", routed); err == nil || len(response) != 0 {
		return errors.New("the marker route was open before the isolated Newt connected")
	}
	if _, err := compose(ctx, 8*time.Second, bytes.NewReader(ca), "exec", "-T", "newt", "sh", "-ec",
		"umask 077; cat > /tmp/pabu-ca.pem"); err != nil {
		return errors.New("could not stage the trusted CA in private Newt memory")
	}
	credentials := bytes.NewBufferString(credential.ID + "\n" + credential.Secret + "\n")
	if _, err := compose(ctx, 8*time.Second, credentials, "exec", "-T", "newt", "sh", "-ec",
		"umask 077; cat > /tmp/pabu-newt.pending; mv /tmp/pabu-newt.pending /tmp/pabu-newt.ready"); err != nil {
		return errors.New("could not stage the existing credential in private Newt memory")
	}
	if err := awaitNewtMarker(ctx, want, func(ctx context.Context) ([]byte, error) {
		return request(ctx, "pangolin", routed)
	}); err != nil {
		return errors.New("the restored Newt route did not return the exact private marker")
	}
	if whileConnected != nil {
		if err := whileConnected(ctx); err != nil {
			return err
		}
	}
	if _, err := compose(ctx, 15*time.Second, nil, "stop", "--timeout", "4", "newt"); err != nil {
		return errors.New("could not stop the isolated Newt to check route dependency")
	}
	if response, err := request(ctx, "pangolin", routed); err == nil || len(response) != 0 {
		return errors.New("the test route was still open with the isolated Newt stopped")
	}
	return nil
}

func awaitNewtMarker(ctx context.Context, expected []byte, request func(context.Context) ([]byte, error)) error {
	deadline, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	tick := time.NewTicker(700 * time.Millisecond)
	defer tick.Stop()
	for deadline.Err() == nil {
		body, err := request(deadline)
		if err == nil && bytes.Equal(body, expected) {
			return nil
		}
		select {
		case <-deadline.Done():
		case <-tick.C:
		}
	}
	return deadline.Err()
}
