// Package serviceinventory projects a few local Docker fields for explicitly
// enrolled names. It does not enumerate containers, connect to a registry, or
// expose environment or arbitrary inspect data.
package serviceinventory

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const (
	MaxManifestBytes = 4096
	maxContainers    = 12
	maxOutput        = 2048
	socket           = "/var/run/docker.sock"
	projection       = `{"name":{{json .Name}},"containerId":{{json .Id}},"configuredImage":{{json .Config.Image}},"imageId":{{json .Image}},"state":{{json .State.Status}}}`
)

var (
	containerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,126}$`)
	instanceID    = regexp.MustCompile(`^[a-f0-9]{64}$`)
	idLike        = regexp.MustCompile(`^[a-fA-F0-9]{1,64}$`)
	imageID       = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	// Deliberately conservative: ordinary registry names (optionally with a
	// port), repository path components and an optional tag or sha256 digest.
	// This is a display guard, not an image resolver.
	imageRef = regexp.MustCompile(`^(?:[a-z0-9][a-z0-9.-]*(?::[0-9]{1,5})?/)?[a-z0-9][a-z0-9._-]*(?:/[a-z0-9][a-z0-9._-]*)*(?::[A-Za-z0-9_][A-Za-z0-9._-]{0,127})?(?:@sha256:[a-f0-9]{64})?$`)
)

type Service struct {
	Container       string   `json:"container"`
	ContainerID     string   `json:"containerId,omitempty"`
	State           string   `json:"state"`
	ConfiguredImage string   `json:"configuredImage,omitempty"`
	ImageID         string   `json:"imageId,omitempty"`
	Detail          string   `json:"detail,omitempty"`
	LocalPin        LocalPin `json:"-"`
}

// ValidContainerID checks the full immutable Docker container identity.
func ValidContainerID(id string) bool { return instanceID.MatchString(id) }

type Report struct {
	Services []Service `json:"services"`
}

type inspect func(context.Context, string) ([]byte, error)

func enrollment(raw []byte) ([]string, error) {
	var manifest struct {
		Containers []string `json:"containers"`
	}
	if len(raw) > MaxManifestBytes || jsonv2.Unmarshal(raw, &manifest, jsonv2.RejectUnknownMembers(true)) != nil ||
		len(manifest.Containers) == 0 || len(manifest.Containers) > maxContainers {
		return nil, errors.New("manifest must contain one to twelve exact enrolled container names")
	}
	seen := make(map[string]bool, len(manifest.Containers))
	for _, name := range manifest.Containers {
		if !containerName.MatchString(name) || idLike.MatchString(name) || seen[name] {
			return nil, errors.New("manifest contains an invalid, ID-like, or duplicate container name")
		}
		seen[name] = true
	}
	return manifest.Containers, nil
}

// RunLocal requires Linux's explicit conventional local Docker socket and a
// trusted system Docker CLI. It ignores the caller's Docker context and env.
func RunLocal(ctx context.Context, manifest []byte) (Report, error) {
	return runLocal(ctx, manifest, nil)
}

// RunLocalWithPins also checks the RepoDigests of explicitly observed images.
// official must select only supported canonical Docker Hub repositories.
func RunLocalWithPins(ctx context.Context, manifest []byte, official func(string) (string, bool)) (Report, error) {
	return runLocal(ctx, manifest, official)
}

func runLocal(ctx context.Context, manifest []byte, official func(string) (string, bool)) (Report, error) {
	names, err := enrollment(manifest)
	if err != nil {
		return Report{}, err
	}
	var report Report
	err = withLocalDocker(func(docker, dir string) error {
		containers := func(ctx context.Context, name string) ([]byte, error) {
			return probe(ctx, docker, dir, name)
		}
		var err error
		report, err = observe(ctx, names, containers)
		if err != nil || official == nil {
			return err
		}
		report, err = addLocalPins(ctx, report, official, containers, func(ctx context.Context, id string) ([]byte, error) {
			if !imageID.MatchString(id) {
				return nil, errors.New("invalid immutable local image identity")
			}
			return probeDocker(ctx, docker, dir, "image", imageProjection, id)
		})
		return err
	})
	return report, err
}

// findDocker locates the trusted system Docker CLI behind the local socket.
// Tests replace it with a fake CLI.
var findDocker = trustedDocker

func trustedDocker() (string, error) {
	info, err := os.Lstat(socket)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		return "", errors.New("the explicit local Docker socket is not available")
	}
	for _, candidate := range []string{"/usr/bin/docker", "/usr/local/bin/docker"} {
		file, err := os.Stat(candidate)
		if err == nil && file.Mode().IsRegular() && file.Mode().Perm()&0100 != 0 {
			return candidate, nil
		}
	}
	return "", errors.New("a trusted system Docker CLI was not found")
}

func withLocalDocker(run func(string, string) error) (resultErr error) {
	docker, err := findDocker()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "pabu-service-inventory-")
	if err != nil {
		return errors.New("could not prepare private Docker CLI settings")
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			resultErr = errors.Join(resultErr, errors.New("could not clean private Docker CLI settings"))
		}
	}()
	return run(docker, dir)
}

func probe(ctx context.Context, docker, settings, name string) ([]byte, error) {
	return probeDocker(ctx, docker, settings, "container", projection, name)
}

func probeDocker(ctx context.Context, docker, settings, kind, template, name string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, docker, "--config", settings, "--host=unix://"+socket,
		kind, "inspect", "--format", template, "--", name)
	cmd.Env = []string{"HOME=" + settings, "PATH=/usr/bin:/bin", "LANG=C"}
	cmd.WaitDelay = 500 * time.Millisecond
	var output boundedOutput
	cmd.Stdout, cmd.Stderr = &output, io.Discard
	if err := cmd.Run(); err != nil || output.truncated {
		return nil, errors.New("local Docker observation unavailable")
	}
	return output.data, nil
}

type boundedOutput struct {
	data      []byte
	truncated bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	n := min(len(p), maxOutput-len(b.data))
	b.data = append(b.data, p[:n]...)
	b.truncated = b.truncated || n != len(p)
	return len(p), nil
}

func observe(ctx context.Context, names []string, call inspect) (Report, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	report := Report{Services: make([]Service, 0, len(names))}
	for _, name := range names {
		if ctx.Err() != nil {
			return Report{}, ctx.Err()
		}
		value, err := call(ctx, name)
		if ctx.Err() != nil {
			return Report{}, ctx.Err()
		}
		if err != nil {
			report.Services = append(report.Services, Service{Container: name, State: "unavailable"})
			continue
		}
		report.Services = append(report.Services, parseProjected(name, value))
	}
	return report, nil
}

func parseProjected(name string, value []byte) Service {
	item := Service{Container: name, State: "unavailable"}
	var data struct {
		Name            string `json:"name"`
		ContainerID     string `json:"containerId"`
		ConfiguredImage string `json:"configuredImage"`
		ImageID         string `json:"imageId"`
		State           string `json:"state"`
	}
	if len(value) > maxOutput || jsonv2.Unmarshal(value, &data, jsonv2.RejectUnknownMembers(true)) != nil ||
		data.Name != "/"+name || !imageID.MatchString(data.ImageID) || !ValidContainerID(data.ContainerID) {
		return item
	}
	switch data.State {
	case "created", "restarting", "running", "removing", "paused", "exited", "dead":
		item.State, item.ImageID, item.ContainerID = data.State, data.ImageID, data.ContainerID
	default:
		return item
	}
	if len(data.ConfiguredImage) <= 256 && !strings.Contains(data.ConfiguredImage, "..") &&
		(imageID.MatchString(data.ConfiguredImage) || imageRef.MatchString(data.ConfiguredImage)) {
		item.ConfiguredImage = data.ConfiguredImage
	} else {
		item.Detail = "configured_image_reference_unrecognized"
	}
	return item
}
