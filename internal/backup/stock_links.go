package backup

import (
	"errors"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Pangolin's installer mounts CrowdSec's config folder at /etc/crowdsec and
// its data folder at /var/lib/crowdsec/data. CrowdSec's stock image fills
// both with links: cscli enables hub items by linking them into the config
// folder, and the image's start script links the data files it ships into
// the data folder. A backup of a stock CrowdSec stack must keep those links,
// and only those, so that a restored CrowdSec starts with the same parsers,
// scenarios and data (F12).
const (
	crowdSecConfigDir  = "config/crowdsec"
	crowdSecDataDir    = "config/crowdsec/db"
	crowdSecConfigRoot = "/etc/crowdsec"
	crowdSecStaging    = "/staging/var/lib/crowdsec/data/"
	// stockLinkMode is the mode a link entry records. Linux links have no
	// mode of their own, so every link is stored and compared as 0777.
	stockLinkMode = 0o777
	// maxLinkTarget is the longest target a USTAR header holds.
	maxLinkTarget = 100
)

// ManifestVersionLinks is the manifest version of a backup that holds
// CrowdSec's stock links. Older versions of this tool refuse such a backup,
// since they read only plain files and folders. A backup without links keeps
// version 1, so every older backup reads exactly as before.
const ManifestVersionLinks = 2

// ErrUnsupportedLink reports a link that is not one of CrowdSec's stock links.
var ErrUnsupportedLink = errors.New("backup links and special files are not supported, except the links CrowdSec's stock image makes in config/crowdsec")

func inside(name, dir string) bool { return strings.HasPrefix(name, dir+"/") }

// validLinkText reports whether a link target is short, valid UTF-8 text
// without control characters.
func validLinkText(target string) bool {
	if target == "" || len(target) > maxLinkTarget || !utf8.ValidString(target) {
		return false
	}
	for _, r := range target {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// stockLink classifies one link by its slash-separated path in the stack and
// its target. A data link points at the image file of its own name, which
// exists only inside the CrowdSec container. A hub link points at another
// path inside the config folder, returned as resolved, which must itself be
// a plain file or folder of the same backup.
func stockLink(name, target string) (resolved string, data, ok bool) {
	if !validLinkText(target) || !inside(name, crowdSecConfigDir) {
		return "", false, false
	}
	base := path.Base(name)
	if path.Dir(name) == crowdSecDataDir && target == crowdSecStaging+base && !strings.HasPrefix(base, "crowdsec.db") {
		return "", true, true
	}
	if path.IsAbs(target) {
		clean := path.Clean(target)
		if !inside(clean, crowdSecConfigRoot) {
			return "", false, false
		}
		resolved = crowdSecConfigDir + strings.TrimPrefix(clean, crowdSecConfigRoot)
	} else {
		resolved = path.Join(path.Dir(name), target)
	}
	if !inside(resolved, crowdSecConfigDir) || resolved == name {
		return "", false, false
	}
	return resolved, false, true
}

// checkStockLinks checks every link entry against the stock CrowdSec rules.
// Every hub link must point at a plain file or folder of the same backup.
// The path to that file holds no link either, since every parent of an entry
// is a folder entry of its own.
func checkStockLinks(entries []Entry) error {
	kinds := make(map[string]Entry, len(entries))
	for _, e := range entries {
		kinds[e.Path] = e
	}
	for _, e := range entries {
		if e.Link == "" {
			continue
		}
		resolved, data, ok := stockLink(e.Path, e.Link)
		if !ok {
			return ErrUnsupportedLink
		}
		if data {
			continue
		}
		target, found := kinds[resolved]
		if !found || target.Link != "" {
			return ErrUnsupportedLink
		}
	}
	return nil
}

// manifestVersion is the version a manifest with these entries must carry.
func manifestVersion(entries []Entry) int {
	for _, e := range entries {
		if e.Link != "" {
			return ManifestVersionLinks
		}
	}
	return 1
}
