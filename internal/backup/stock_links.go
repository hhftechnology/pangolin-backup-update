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
// a plain file or folder of the same backup. via lists the folders the
// target passes through on the way, which must be plain folders too.
func stockLink(name, target string) (resolved string, via []string, data, ok bool) {
	if !validLinkText(target) || !inside(name, crowdSecConfigDir) {
		return "", nil, false, false
	}
	base := path.Base(name)
	if path.Dir(name) == crowdSecDataDir && target == crowdSecStaging+base && !strings.HasPrefix(base, "crowdsec.db") {
		return "", nil, true, true
	}
	start, parts := path.Dir(name), strings.Split(target, "/")
	if path.IsAbs(target) {
		if parts, ok = cutConfigRoot(parts); !ok {
			return "", nil, false, false
		}
		start = crowdSecConfigDir
	}
	resolved, via, ok = walkLinkTarget(start, parts)
	if !ok || !inside(resolved, crowdSecConfigDir) || resolved == name {
		return "", nil, false, false
	}
	return resolved, via, false, true
}

// cutConfigRoot drops the leading /etc/crowdsec from an absolute target's
// components, and refuses a target that does not start with it.
func cutConfigRoot(parts []string) ([]string, bool) {
	want := strings.Split(strings.TrimPrefix(crowdSecConfigRoot, "/"), "/")
	for len(want) > 0 && len(parts) > 0 {
		part := parts[0]
		parts = parts[1:]
		if part == "" || part == "." {
			continue
		}
		if part != want[0] {
			return nil, false
		}
		want = want[1:]
	}
	return parts, len(want) == 0
}

// walkLinkTarget follows a target's components from start the way the kernel
// does: every component with more after it is a folder that the kernel passes
// through, and is returned in via, start included. A ".." after a link would
// climb from where the link points, not from where it sits, so the caller
// requires every folder in via to be a plain folder, and cleaning the target
// as text first could hide such a link (F12). The walk never climbs out of
// config/crowdsec, which the container sees as /etc/crowdsec.
func walkLinkTarget(start string, parts []string) (resolved string, via []string, ok bool) {
	cur := start
	via = []string{start}
	for i, part := range parts {
		switch part {
		case "", ".":
		case "..":
			if cur == crowdSecConfigDir {
				return "", nil, false
			}
			cur = path.Dir(cur)
		default:
			cur += "/" + part
			if i < len(parts)-1 {
				via = append(via, cur)
			}
		}
	}
	return cur, via, true
}

// stockLinkOK reports whether a link entry is a stock CrowdSec link within a
// tree whose entries are listed in kinds by path. A hub link must point at a
// plain file or folder of the tree, through plain folders only.
func stockLinkOK(kinds map[string]Entry, e Entry) bool {
	resolved, via, data, ok := stockLink(e.Path, e.Link)
	if !ok || data {
		return ok
	}
	for _, dir := range via {
		if folder, found := kinds[dir]; !found || !folder.Directory || folder.Link != "" {
			return false
		}
	}
	target, found := kinds[resolved]
	return found && target.Link == ""
}

// checkStockLinks checks every link entry against the stock CrowdSec rules.
func checkStockLinks(entries []Entry) error {
	kinds := make(map[string]Entry, len(entries))
	for _, e := range entries {
		kinds[e.Path] = e
	}
	for _, e := range entries {
		if e.Link != "" && !stockLinkOK(kinds, e) {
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
