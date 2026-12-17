// Package updateplan builds read-only proposed image changes from a recorded
// service inventory. It neither approves nor applies an update.
package updateplan

import (
	"crypto/sha256"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/hhftechnology/pangolin-backup-update/internal/serviceinventory"
	"github.com/hhftechnology/pangolin-backup-update/internal/upstream"
)

const MaxInventoryBytes = 16 << 10
const MaxTargetsBytes = 8 << 10
const MaxServices = 12

var (
	namePattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,126}$`)
	digestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
)

type Target struct {
	Container       string `json:"container"`
	ExpectedImageID string `json:"expectedImageId"`
	TargetImage     string `json:"targetImage"`
}

type Change struct {
	Container     string `json:"container"`
	SourceImage   string `json:"sourceImage,omitempty"`
	SourceImageID string `json:"sourceImageId,omitempty"`
	TargetImage   string `json:"targetImage"`
	Status        string `json:"status"`
}

type Preview struct {
	DryRun              bool     `json:"dryRun"`
	PlanSHA256          string   `json:"planSha256,omitempty"`
	CanApply            bool     `json:"canApply"`
	Changes             []Change `json:"changes"`
	RequiredBeforeApply []string `json:"requiredBeforeApply"`
}

// Build requires a pinned target and the reviewed local image identity for
// each selected service. A stale or unknown observation can only hold work.
func Build(inventoryJSON, targetJSON []byte) (Preview, error) {
	var inventory serviceinventory.Report
	if len(inventoryJSON) > MaxInventoryBytes ||
		jsonv2.Unmarshal(inventoryJSON, &inventory, jsonv2.RejectUnknownMembers(true)) != nil ||
		len(inventory.Services) == 0 || len(inventory.Services) > MaxServices {
		return Preview{}, errors.New("expected a bounded service-inventory report")
	}
	var input struct {
		Targets []Target `json:"targets"`
	}
	if len(targetJSON) > MaxTargetsBytes ||
		jsonv2.Unmarshal(targetJSON, &input, jsonv2.RejectUnknownMembers(true)) != nil ||
		len(input.Targets) == 0 || len(input.Targets) > MaxServices {
		return Preview{}, errors.New("expected one to twelve explicit update targets")
	}
	byName := make(map[string]serviceinventory.Service, len(inventory.Services))
	for _, svc := range inventory.Services {
		if _, duplicate := byName[svc.Container]; duplicate || !namePattern.MatchString(svc.Container) {
			return Preview{}, errors.New("inventory contains an invalid or duplicate container name")
		}
		byName[svc.Container] = svc
	}
	result := Preview{DryRun: true, Changes: make([]Change, 0, len(input.Targets)), RequiredBeforeApply: []string{
		"verify compatibility for the exact service versions",
		"rehearse recovery and rollback using a verified backup of this stack",
		"recheck the enrolled container and image identities immediately before any change",
	}}
	seen := make(map[string]bool, len(input.Targets))
	for _, target := range input.Targets {
		svc, enrolled := byName[target.Container]
		repository, canonical, ok := image(target.TargetImage, true)
		if !enrolled || seen[target.Container] || !digestPattern.MatchString(target.ExpectedImageID) || !ok {
			return Preview{}, errors.New("target must be unique and enrolled, with expected local image ID and a pinned stable image from an approved repository")
		}
		seen[target.Container] = true
		entry := Change{Container: target.Container, TargetImage: canonical}
		sourceRepo, source, known := image(svc.ConfiguredImage, false)
		if known {
			entry.SourceImage = source
		}
		if digestPattern.MatchString(svc.ImageID) {
			entry.SourceImageID = svc.ImageID
		}
		switch {
		case svc.State != "running" || entry.SourceImageID == "" || !known:
			entry.Status = "held_incomplete_observation"
		case svc.ImageID != target.ExpectedImageID:
			entry.Status = "held_current_image_changed"
		case repository != sourceRepo:
			entry.Status = "held_repository_changed"
		case canonical == source:
			entry.Status = "unchanged"
		default:
			entry.Status = "review_required"
		}
		result.Changes = append(result.Changes, entry)
	}
	// A fingerprint identifies what was reviewed, not who reviewed it, which
	// host supplied it, whether a restore worked, or permission to apply it.
	fingerprint, err := reviewFingerprint(result.Changes, byName)
	if err != nil {
		return Preview{}, err
	}
	result.PlanSHA256 = fingerprint
	return result, nil
}

func reviewFingerprint(changes []Change, byName map[string]serviceinventory.Service) (string, error) {
	type pin struct {
		Name        string `json:"name"`
		ContainerID string `json:"containerId"`
		Source      string `json:"source"`
		ImageID     string `json:"imageId"`
		Target      string `json:"target"`
	}
	pins := make([]pin, 0, len(changes))
	hasChange := false
	seen := make(map[string]bool, len(changes))
	for _, change := range changes {
		instance := byName[change.Container].ContainerID
		if !serviceinventory.ValidContainerID(instance) || seen[instance] ||
			(change.Status != "review_required" && change.Status != "unchanged") {
			return "", nil
		}
		seen[instance] = true
		hasChange = hasChange || change.Status == "review_required"
		pins = append(pins, pin{
			Name: change.Container, ContainerID: instance, Source: change.SourceImage,
			ImageID: change.SourceImageID, Target: change.TargetImage,
		})
	}
	if !hasChange {
		return "", nil
	}
	slices.SortFunc(pins, func(a, b pin) int { return strings.Compare(a.Name, b.Name) })
	body, err := jsonv2.Marshal(pins)
	if err != nil {
		return "", errors.New("could not encode reviewed image identities")
	}
	sum := sha256.Sum256(append([]byte("pabu/update-plan/v1\x00"), body...))
	return hex.EncodeToString(sum[:]), nil
}

func image(ref string, requirePinned bool) (repository, canonical string, ok bool) {
	if len(ref) > 240 {
		return "", "", false
	}
	tagged, digest, hasDigest := strings.Cut(ref, "@")
	pos := strings.LastIndexByte(tagged, ':')
	if pos < 1 || !upstream.ValidInstalled(tagged[pos+1:]) || (hasDigest && !digestPattern.MatchString(digest)) ||
		(requirePinned && !hasDigest) {
		return "", "", false
	}
	repository = tagged[:pos]
	repository = strings.TrimPrefix(repository, "docker.io/")
	if repository == "traefik" {
		repository = "library/traefik"
	}
	switch repository {
	case "fosrl/pangolin", "fosrl/gerbil", "fosrl/newt", "library/traefik", "crowdsecurity/crowdsec":
	default:
		return "", "", false
	}
	suffix := tagged[pos:]
	if hasDigest {
		suffix += "@" + digest
	}
	return "docker.io/" + repository, "docker.io/" + repository + suffix, true
}
