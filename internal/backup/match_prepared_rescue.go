package backup

import (
	"context"
	"errors"
)

// MatchPreparedRescue compares the exact private restored tree to a manifest
// obtained by verifying the encrypted backup. It never makes a tar file or
// boots anything. Rehearsal must still use its own immutable extraction.
func MatchPreparedRescue(ctx context.Context, dir string, trusted Manifest, limits Limits) error {
	if _, err := canonicalDirectory(dir, true); err != nil {
		return errors.New("the approved staging tree is not a canonical private directory")
	}
	observed, err := scanTreeManifest(ctx, dir, limits)
	if err != nil || ctx.Err() != nil {
		return errors.New("could not read the approved private staging tree")
	}
	if observed.Version != trusted.Version || len(observed.Entries) != len(trusted.Entries) {
		return errors.New("the staged tree no longer matches the approved backup")
	}
	expected := make(map[string]Entry, len(trusted.Entries))
	for _, e := range trusted.Entries {
		switch {
		case e.Directory:
			e.Mode = 0700
		case e.Link != "":
			e.Mode = stockLinkMode
		default:
			e.Mode = 0600
		}
		expected[e.Path] = e
	}
	for _, actual := range observed.Entries {
		if wanted, ok := expected[actual.Path]; !ok || wanted != actual {
			return errors.New("the staged tree no longer matches the approved backup")
		}
	}
	return nil
}
