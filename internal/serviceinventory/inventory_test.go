package serviceinventory

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestEnrollmentRejectsAmbiguousOrUnboundedInput(t *testing.T) {
	for _, raw := range []string{
		`{"containers":[]}`, `{"containers":["pangolin","pangolin"]}`,
		`{"containers":["*"]}`, `{"containers":["--all"]}`, `{"containers":["/pangolin"]}`,
		`{"containers":["deadbeef"]}`, `{"containers":["1234"]}`, `{"containers":["Pangolin Service"]}`,
		`{"containers":["pangolin"],"socket":"tcp://remote"}`,
		`{"containers":["pangolin"],"containers":["unrelated"]}`, `{"containers":["pangolin"]} {}`,
		strings.Repeat(" ", MaxManifestBytes+1),
	} {
		if _, err := enrollment([]byte(raw)); err == nil {
			t.Errorf("accepted invalid enrollment %s", raw[:min(70, len(raw))])
		}
	}
	raw, err := json.Marshal(map[string][]string{"containers": {
		"svc-a", "svc-b", "svc-c", "svc-d", "svc-e", "svc-f", "svc-g", "svc-h", "svc-i", "svc-j", "svc-k", "svc-l", "svc-m",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := enrollment(raw); err == nil {
		t.Fatal("more than 12 rows accepted")
	}
}

func TestOnlyEnrolledNamesAndApprovedFieldsAreReturned(t *testing.T) {
	raw := []byte(`{"containers":["pangolin","planned","private-service","stopped","legacy"]}`)
	names, err := enrollment(raw)
	if err != nil {
		t.Fatal(err)
	}
	id := "sha256:" + strings.Repeat("1", 64)
	containerID := strings.Repeat("d", 64)
	var calls []string
	report, err := observe(t.Context(), names, func(_ context.Context, name string) ([]byte, error) {
		calls = append(calls, name)
		switch name {
		case "pangolin":
			return []byte(`{"name":"/pangolin","containerId":"` + containerID + `","configuredImage":"docker.io/fosrl/pangolin:1.28.3","imageId":"` + id + `","state":"running"}`), nil
		case "planned":
			return nil, errors.New("unredacted Docker error content")
		case "private-service":
			return []byte(`{"name":"/unrelated","containerId":"` + containerID + `","configuredImage":"registry.internal/unrelated:unstable","imageId":"` + id + `","state":"running"}`), nil
		case "stopped":
			return []byte(`{"name":"/stopped","containerId":"` + containerID + `","configuredImage":"registry.example:5000/nested/org/service@sha256:` + strings.Repeat("b", 64) + `","imageId":"` + id + `","state":"exited"}`), nil
		case "legacy":
			return []byte(`{"name":"/legacy","containerId":"` + containerID + `","configuredImage":"https://private:password@registry/name","imageId":"` + id + `","state":"created"}`), nil
		default:
			t.Fatalf("unexpected attempt to inspect %s", name)
			return nil, nil
		}
	})
	if err != nil || !reflect.DeepEqual(calls, names) {
		t.Fatalf("unexpected attempts %v, err=%v", calls, err)
	}
	result := report.Services
	if len(result) != len(names) || result[0].State != "running" || result[0].ConfiguredImage != "docker.io/fosrl/pangolin:1.28.3" ||
		result[0].ImageID != id || result[0].ContainerID != containerID || result[1].State != "unavailable" || result[2].State != "unavailable" ||
		result[3].State != "exited" || !strings.Contains(result[3].ConfiguredImage, "@sha256:") ||
		result[4].Detail != "configured_image_reference_unrecognized" || result[4].ConfiguredImage != "" {
		t.Fatalf("unexpected result %+v", result)
	}
	body, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"unrelated", "unredacted", "password"} {
		if strings.Contains(string(body), secret) {
			t.Fatalf("unapproved input escaped the projection: %s", body)
		}
	}
}

func TestProjectedOutputRequiresExactNameAndImmutableIDs(t *testing.T) {
	containerID := strings.Repeat("d", 64)
	for _, raw := range []string{
		`{"name":"/pangolin","containerId":"` + containerID + `","configuredImage":"pangolin:latest","imageId":"pangolin:latest","state":"running"}`,
		`{"name":"/pangolin","containerId":"` + containerID + `","configuredImage":"pangolin:latest","imageId":"sha256:` + strings.Repeat("f", 64) + `","state":"running","env":["SECRET"]}`,
		`{"name":"/pangolin","containerId":"` + containerID + `","configuredImage":"pangolin:latest","imageId":"sha256:` + strings.Repeat("f", 64) + `","state":"not-a-known-state"}`,
		`{"name":"/pangolin","containerId":"abcdef","configuredImage":"pangolin:latest","imageId":"sha256:` + strings.Repeat("f", 64) + `","state":"running"}`,
		strings.Repeat("x", maxOutput+1),
	} {
		result := parseProjected("pangolin", []byte(raw))
		if result.State != "unavailable" || result.ImageID != "" || result.ContainerID != "" || result.ConfiguredImage != "" {
			t.Fatalf("accepted malformed projection: %+v", result)
		}
	}
}

func TestDockerCommandUsesFixedProjectionAndLocalSocket(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("local CLI fixture uses Linux shell")
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "docker")
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\"\nprintf 'docker-host-env:%s\\n' \"${DOCKER_HOST-unset}\"\nprintf 'stdout-only\\n' >&2\n"
	if err := os.WriteFile(fake, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_HOST", "tcp://unapproved.invalid:2375")
	got, err := probe(t.Context(), fake, dir, "pangolin")
	want := []string{"--config", dir, "--host=unix:///var/run/docker.sock", "container", "inspect", "--format", projection, "--", "pangolin", "docker-host-env:unset", ""}
	if err != nil || string(got) != strings.Join(want, "\n") {
		t.Fatalf("wrong argv, env or output filtering: %q, %v", got, err)
	}
	body = "#!/bin/sh\nhead -c 4096 /dev/zero\n"
	if err := os.WriteFile(fake, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	if got, err = probe(t.Context(), fake, dir, "pangolin"); err == nil || got != nil {
		t.Fatal("oversized output was retained")
	}
}
