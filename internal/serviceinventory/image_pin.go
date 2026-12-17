package serviceinventory

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"strings"
	"time"
)

const imageProjection = `{"id":{{json .Id}},"repoDigests":{{if le (len .RepoDigests) 16}}{{json .RepoDigests}}{{else}}["limit-exceeded"]{{end}}}`

// LocalPin says only whether the same configured official repository and
// digest were seen in Docker metadata for the observed image ID.
type LocalPin struct {
	State  string
	Digest string
}

func canonicalHubRepo(value string) string {
	value = strings.TrimPrefix(value, "docker.io/")
	if value == "traefik" {
		return "library/traefik"
	}
	return value
}

func addLocalPins(ctx context.Context, report Report, official func(string) (string, bool), containers, images inspect) (Report, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for i, current := range report.Services {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		repo, known := official(current.ConfiguredImage)
		if current.State != "running" || !imageID.MatchString(current.ImageID) || !known {
			continue
		}
		_, digest, pinned := strings.Cut(current.ConfiguredImage, "@")
		if !pinned || !imageID.MatchString(digest) {
			report.Services[i].LocalPin.State = "not_pinned"
			continue
		}
		data, err := images(ctx, current.ImageID)
		if err != nil {
			report.Services[i].LocalPin.State = "unavailable"
			continue
		}
		pin := matchLocalPin(data, current.ImageID, repo, digest)
		if pin.State == "matched" {
			latest, err := containers(ctx, current.Container)
			if err != nil || parseProjected(current.Container, latest) != current {
				// A positive result must still refer to the same live
				// container after reading its immutable image metadata.
				pin = LocalPin{State: "observation_changed"}
				report.Services[i] = Service{Container: current.Container, State: "unavailable"}
			}
		}
		report.Services[i].LocalPin = pin
	}
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	return report, nil
}

func matchLocalPin(raw []byte, image, repo, digest string) LocalPin {
	var observed struct {
		ID          string   `json:"id"`
		RepoDigests []string `json:"repoDigests"`
	}
	if len(raw) > maxOutput || jsonv2.Unmarshal(raw, &observed, jsonv2.RejectUnknownMembers(true)) != nil ||
		observed.ID != image || len(observed.RepoDigests) > 16 {
		return LocalPin{State: "unavailable"}
	}
	for _, value := range observed.RepoDigests {
		if value == "limit-exceeded" {
			return LocalPin{State: "unavailable"}
		}
		name, hash, found := strings.Cut(value, "@")
		if found && canonicalHubRepo(name) == repo && imageID.MatchString(hash) && hash == digest {
			return LocalPin{State: "matched", Digest: digest}
		}
	}
	return LocalPin{State: "not_confirmed"}
}

// ResolveLocalTargets reads exact pinned references; Docker inspect never
// pulls an absent image. The caller provides the official-repository policy.
func ResolveLocalTargets(ctx context.Context, targets []string, official func(string) (string, bool)) ([]string, error) {
	if len(targets) == 0 || len(targets) > 12 {
		return nil, errors.New("expected one to twelve reviewed pinned image targets")
	}
	resolved := make([]string, len(targets))
	err := withLocalDocker(func(docker, dir string) error {
		for i, target := range targets {
			repo, known := official(target)
			_, digest, pinned := strings.Cut(target, "@")
			if !known || !pinned || !imageID.MatchString(digest) {
				return errors.New("target image is not a pinned official stable release")
			}
			data, err := probeDocker(ctx, docker, dir, "image", imageProjection, target)
			if err != nil {
				return errors.New("could not confirm a reviewed target image locally; no image was pulled")
			}
			var identity struct {
				ID string `json:"id"`
			}
			if jsonv2.Unmarshal(data, &identity) != nil || !imageID.MatchString(identity.ID) ||
				matchLocalPin(data, identity.ID, repo, digest).State != "matched" {
				return errors.New("local image metadata did not confirm a reviewed target digest")
			}
			resolved[i] = identity.ID
		}
		return ctx.Err()
	})
	if err != nil {
		return nil, err
	}
	return resolved, nil
}
