package upstream

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
)

// ServiceRelease is an advisory about a configured image tag on a currently
// observed container. A tag is not proof of the binary's running version.
type ServiceRelease struct {
	Container      string  `json:"container"`
	Component      string  `json:"component,omitempty"`
	ImageID        string  `json:"imageId,omitempty"`
	VersionTag     string  `json:"versionTag,omitempty"`
	State          string  `json:"state"`
	Status         string  `json:"status"`
	Release        *Report `json:"release,omitempty"`
	LocalPinState  string  `json:"localPinState,omitempty"`
	LocalPinDigest string  `json:"localPinDigest,omitempty"`
}

type ServiceReport struct {
	ObservedAt time.Time        `json:"observedAt"`
	Services   []ServiceRelease `json:"services"`
	CanApply   bool             `json:"canApply"`
}

type officialRelease struct{ component, repo string }

// Only these distribution repositories can choose an upstream. The input
// cannot supply a hostname, request path, image pull, or arbitrary registry.
var officialImages = map[string]officialRelease{
	"fosrl/pangolin":         {"Pangolin", "fosrl/pangolin"},
	"fosrl/gerbil":           {"Gerbil", "fosrl/gerbil"},
	"fosrl/newt":             {"Newt", "fosrl/newt"},
	"library/traefik":        {"Traefik", "traefik/traefik"},
	"crowdsecurity/crowdsec": {"CrowdSec", "crowdsecurity/crowdsec"},
}

func officialImage(reference string) (officialRelease, string, bool) {
	repo, tag := splitOfficialRef(reference)
	upstream, ok := officialImages[repo]
	return upstream, tag, ok
}

// OfficialStableRepository allows local pin checks for only known stable
// image references, without resolving, pulling or inspecting any tag.
func OfficialStableRepository(reference string) (string, bool) {
	repo, tag := splitOfficialRef(reference)
	_, ok := officialImages[repo]
	return repo, ok && ValidInstalled(tag)
}

func splitOfficialRef(reference string) (repo, tag string) {
	tagged, _, _ := strings.Cut(reference, "@")
	// A colon in a registry address is not a version tag.
	if i := strings.LastIndexByte(tagged, ':'); i > strings.LastIndexByte(tagged, '/') {
		tagged, tag = tagged[:i], tagged[i+1:]
	}
	repo = strings.TrimPrefix(tagged, "docker.io/")
	if repo == "traefik" {
		repo = "library/traefik"
	}
	return repo, tag
}

// CheckServices is bounded by the allowlisted components. It observes no
// Docker socket itself and never installs images. Each upstream is requested
// at most once, even if several enrolled services use the same component.
func CheckServices(ctx context.Context, services serviceinventory.Report) ServiceReport {
	return checkServices(ctx, upstreamClient, services, time.Now().UTC())
}

func checkServices(ctx context.Context, client *http.Client, inventory serviceinventory.Report, now time.Time) ServiceReport {
	ctx, cancel := context.WithTimeout(ctx, 27*time.Second)
	defer cancel()
	result := ServiceReport{ObservedAt: now, Services: make([]ServiceRelease, 0, len(inventory.Services))}
	type lookup struct {
		report Report
		err    error
	}
	cache := make(map[string]lookup)
	for _, service := range inventory.Services {
		item := ServiceRelease{Container: service.Container, ImageID: service.ImageID, State: service.State,
			LocalPinState: service.LocalPin.State, LocalPinDigest: service.LocalPin.Digest}
		source, version, known := officialImage(service.ConfiguredImage)
		item.Component = source.component
		switch {
		case service.State != "running":
			item.Status = "not_running"
		case !known:
			item.Status = "unsupported_image"
		case !ValidInstalled(version):
			item.Status = "unknown_version_tag"
		default:
			item.VersionTag = version
			page := "https://github.com/" + source.repo + "/releases/tag/"
			out, found := cache[source.repo]
			if !found {
				out.report, out.err = checkOfficial(ctx, client, version, "https://api.github.com/repos/"+source.repo+"/releases/latest", page)
				cache[source.repo] = out
			}
			switch {
			case errors.Is(out.err, ErrRateLimited):
				item.Status = "rate_limited"
			case out.err != nil:
				item.Status = "release_unavailable"
			default:
				comparison := compare(version, out.report.Tag, page)
				item.Status, item.Release = string(comparison.Status), &comparison
			}
		}
		result.Services = append(result.Services, item)
	}
	return result
}
