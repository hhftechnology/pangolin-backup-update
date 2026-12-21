package upstream

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

const (
	controllerReleaseAPI  = "https://api.github.com/repos/hhftechnology/pangolin-backup-update/releases/latest"
	controllerReleasePage = "https://github.com/hhftechnology/pangolin-backup-update/releases/tag/"
)

// Controller release states, beyond the shared Status values.
const (
	// Development means the controller is a dev build, so it is compared with
	// nothing; Latest still names the newest stable release when there is one.
	Development Status = "development"
	// NoRelease means no stable controller release has been published yet.
	NoRelease Status = "no_release"
	// Unavailable means GitHub could not be read just now.
	Unavailable Status = "unavailable"
)

// ControllerRelease compares this controller's own version with the newest
// stable release of the dashboard image. It never downloads or installs it.
type ControllerRelease struct {
	Installed  string `json:"installed"`
	Status     Status `json:"status"`
	Latest     string `json:"latest,omitempty"`
	Tag        string `json:"tag,omitempty"`
	ReleaseURL string `json:"releaseURL,omitempty"`
}

// CheckController looks up the newest stable controller release.
func CheckController(ctx context.Context, installed string) ControllerRelease {
	return checkController(ctx, upstreamClient, installed, controllerReleaseAPI)
}

func checkController(ctx context.Context, client *http.Client, installed, api string) ControllerRelease {
	result := ControllerRelease{Installed: strings.TrimPrefix(installed, "v")}
	stable := ValidInstalled(installed)
	compareWith := installed
	if !stable {
		// Any stable tag compares as newer than 0.0.0, so a development
		// build still learns the newest release.
		compareWith = "0.0.0"
	}
	report, err := checkOfficial(ctx, client, compareWith, api, controllerReleasePage)
	switch {
	case errors.Is(err, ErrReleaseNotFound):
		result.Status = NoRelease
		return result
	case err != nil:
		result.Status = Unavailable
		return result
	}
	result.Latest, result.Tag, result.ReleaseURL = report.Latest, report.Tag, report.ReleaseURL
	result.Status = report.Status
	if !stable {
		result.Status = Development
	}
	return result
}
