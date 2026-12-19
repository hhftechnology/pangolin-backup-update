//go:build linux

package serviceinventory

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	fakeContainerID = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	fakeImageID     = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	fakePinned      = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	fakeTargetPin   = "sha256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	fakeTargetID    = "sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
)

// useFakeDocker answers container and image inspect calls the way Docker
// prints the fixed projections.
func useFakeDocker(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "docker")
	script := `#!/bin/sh
kind=$4
for last; do :; done
case "$kind:$last" in
container:pangolin) echo '{"name":"/pangolin","containerId":"` + fakeContainerID + `","configuredImage":"docker.io/fosrl/pangolin:1.28.3@` + fakePinned + `","imageId":"` + fakeImageID + `","state":"running"}' ;;
container:gerbil) echo '{"name":"/gerbil","containerId":"` + fakeContainerID + `","configuredImage":"docker.io/fosrl/gerbil:1.2.0","imageId":"` + fakeImageID + `","state":"running"}' ;;
image:` + fakeImageID + `) echo '{"id":"` + fakeImageID + `","repoDigests":["fosrl/pangolin@` + fakePinned + `"]}' ;;
image:docker.io/fosrl/pangolin:1.28.4@` + fakeTargetPin + `) echo '{"id":"` + fakeTargetID + `","repoDigests":["fosrl/pangolin@` + fakeTargetPin + `"]}' ;;
*) exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	previous := findDocker
	findDocker = func() (string, error) { return bin, nil }
	t.Cleanup(func() { findDocker = previous })
}

func officialRepo(image string) (string, bool) {
	for _, repo := range []string{"fosrl/pangolin", "fosrl/gerbil"} {
		if strings.Contains(image, repo+":") || strings.Contains(image, repo+"@") {
			return repo, true
		}
	}
	return "", false
}

func TestRunLocalWithFakeDocker(t *testing.T) {
	useFakeDocker(t)
	manifest := []byte(`{"containers":["pangolin","gerbil","missing"]}`)
	report, err := RunLocal(t.Context(), manifest)
	if err != nil || len(report.Services) != 3 || report.Services[0].State != "running" || report.Services[2].State != "unavailable" {
		t.Fatalf("report %+v %v", report, err)
	}
	pinned, err := RunLocalWithPins(t.Context(), manifest, officialRepo)
	if err != nil {
		t.Fatal(err)
	}
	if got := pinned.Services[0].LocalPin; got.State != "matched" || got.Digest != fakePinned {
		t.Fatalf("pangolin pin %+v", got)
	}
	if got := pinned.Services[1].LocalPin.State; got != "not_pinned" {
		t.Fatalf("gerbil pin %q", got)
	}
	if _, err := RunLocal(t.Context(), []byte(`{"containers":[]}`)); err == nil {
		t.Fatal("empty manifest accepted")
	}
}

func TestResolveLocalTargets(t *testing.T) {
	useFakeDocker(t)
	target := "docker.io/fosrl/pangolin:1.28.4@" + fakeTargetPin
	ids, err := ResolveLocalTargets(t.Context(), []string{target}, officialRepo)
	if err != nil || len(ids) != 1 || ids[0] != fakeTargetID {
		t.Fatalf("resolved %v %v", ids, err)
	}
	for name, targets := range map[string][]string{
		"none":       nil,
		"unpinned":   {"docker.io/fosrl/pangolin:1.28.4"},
		"unofficial": {"docker.io/other/pangolin@" + fakeTargetPin},
		"absent":     {"docker.io/fosrl/pangolin:9.9.9@" + fakePinned},
	} {
		if _, err := ResolveLocalTargets(t.Context(), targets, officialRepo); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestLocalDockerUnavailable(t *testing.T) {
	previous := findDocker
	findDocker = func() (string, error) { return "", errors.New("no docker") }
	t.Cleanup(func() { findDocker = previous })
	if _, err := RunLocal(t.Context(), []byte(`{"containers":["pangolin"]}`)); err == nil {
		t.Fatal("ran without Docker")
	}
	if _, err := trustedDocker(); err == nil {
		t.Log("this machine has a local Docker socket and CLI")
	}
}
