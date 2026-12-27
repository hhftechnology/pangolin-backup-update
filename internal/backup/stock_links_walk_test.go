//go:build linux

package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

// walkNode is one entry of a crafted CrowdSec tree: a folder (body ""
// and link ""), a file, or a link.
type walkNode struct{ name, body, link string }

func (n walkNode) folder() bool { return n.body == "" && n.link == "" }

// A ".." after a link climbs from where that link points. Both trees hold a
// hub link (jump) to a plain folder, and a second link whose target goes
// through jump and climbs back out. Cleaned as text, that target names a
// plain file inside config/crowdsec; the kernel resolves it outside.
var linkWalkEscapes = map[string]struct {
	nodes  []walkNode
	escape string // the link that escapes
}{
	"through a deep hub link": {[]walkNode{
		{name: "config/crowdsec/empty"},
		{name: "config/crowdsec/passwd", body: "decoy\n"},
		{name: "config/crowdsec/hub/a"},
		{name: "config/crowdsec/hub/a/b"},
		{name: "config/crowdsec/hub/a/b/jump", link: "../../../empty"},
		{name: "config/crowdsec/selected", link: "hub/a/b/jump/../../../../passwd"},
	}, "config/crowdsec/selected"},
	"through a short hub link": {[]walkNode{
		{name: "config/crowdsec/empty"},
		{name: "config/crowdsec/secret.txt", body: "decoy\n"},
		{name: "config/crowdsec/hub/jump", link: "../empty"},
		{name: "config/crowdsec/leak.txt", link: "hub/jump/../../secret.txt"},
	}, "config/crowdsec/leak.txt"},
	"absolute through a hub link": {[]walkNode{
		{name: "config/crowdsec/empty"},
		{name: "config/crowdsec/secret.txt", body: "decoy\n"},
		{name: "config/crowdsec/hub/jump", link: "../empty"},
		{name: "config/crowdsec/leak.txt", link: "/etc/crowdsec/hub/jump/../../secret.txt"},
	}, "config/crowdsec/leak.txt"},
}

// writeWalkNodes adds the nodes to a stock CrowdSec stack on disk.
func writeWalkNodes(t *testing.T, root string, nodes []walkNode) {
	t.Helper()
	for _, n := range nodes {
		p := filepath.Join(root, filepath.FromSlash(n.name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		var err error
		switch {
		case n.link != "":
			err = os.Symlink(n.link, p)
		case n.folder():
			err = os.Mkdir(p, 0o700)
		default:
			err = os.WriteFile(p, []byte(n.body), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestStockLinksRefuseAClimbThroughALink(t *testing.T) {
	for name, c := range linkWalkEscapes {
		t.Run(name, func(t *testing.T) {
			root := stockStack(t)
			writeWalkNodes(t, root, c.nodes)
			if _, err := Create(&bytes.Buffer{}, root, DefaultLimits()); !errors.Is(err, ErrUnsupportedLink) {
				t.Fatalf("create: %v", err)
			}
			if _, err := scanTreeManifest(context.Background(), root, DefaultLimits()); !errors.Is(err, ErrUnsupportedLink) {
				t.Fatalf("scan: %v", err)
			}
			if _, err := ReviewStagedSource(context.Background(), root, DefaultLimits(), false); !errors.Is(err, ErrUnsupportedLink) {
				t.Fatalf("review: %v", err)
			}
			// jump itself is a stock-shaped hub link to a plain folder; only
			// the link that climbs through it is unsafe.
			if report, err := CheckStackOwner(root, uint32(os.Geteuid())); err != nil || len(report.Unsafe) != 1 || report.Unsafe[0] != c.escape {
				t.Fatalf("check-stack: %+v %v", report, err)
			}

			items, entries := walkArchive(t, c.nodes)
			archive := func() *bytes.Buffer {
				return archiveOf(t, append(items, manifestItem(t, Manifest{Version: ManifestVersionLinks, Entries: entries})), nil)
			}
			if _, err := Verify(archive(), DefaultLimits()); !errors.Is(err, ErrUnsupportedLink) {
				t.Fatalf("verify: %v", err)
			}
			dst := filepath.Join(t.TempDir(), "restored")
			if _, err := Restore(archive(), dst, DefaultLimits()); !errors.Is(err, ErrUnsupportedLink) {
				t.Fatalf("restore: %v", err)
			}
			if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("refused archive left %s: %v", dst, err)
			}

			stage := stackStage(t)
			err := ExtractStackFiles(context.Background(), bytes.NewReader(walkStream(t, c.nodes)), stage, 1<<20, 40)
			if !errors.Is(err, ErrStackFiles) || !errors.Is(err, ErrUnsupportedLink) {
				t.Fatalf("extract: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(stage, filepath.FromSlash(c.escape))); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("refused link was made: %v", err)
			}
		})
	}
}

// The short tree really does escape: the kernel resolves the link to
// config/secret.txt, outside CrowdSec's folder, not to the decoy.
func TestLinkWalkEscapeIsReal(t *testing.T) {
	c := linkWalkEscapes["through a short hub link"]
	root := stockStack(t)
	writeWalkNodes(t, root, c.nodes)
	if err := os.WriteFile(filepath.Join(root, "config", "secret.txt"), []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(c.escape)))
	if err != nil || got != filepath.Join(root, "config", "secret.txt") {
		t.Fatalf("resolves to %q %v", got, err)
	}
}

// Folders on a stock target's way that are plain folders still pass.
func TestStockLinksClimbThroughPlainFolders(t *testing.T) {
	root := stockStack(t)
	writeWalkNodes(t, root, []walkNode{
		{name: "config/crowdsec/plain/a.yaml", link: "../hub/scenarios/./crowdsecurity/../crowdsecurity/http-probing.yaml"},
		{name: "config/crowdsec/plain/b.yaml", link: "/etc/crowdsec/hub/collections/../scenarios/crowdsecurity/http-probing.yaml"},
	})
	var buf bytes.Buffer
	if _, err := Create(&buf, root, DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(bytes.NewReader(buf.Bytes()), DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	if report, err := CheckStackOwner(root, uint32(os.Geteuid())); err != nil || len(report.Unsafe) != 0 {
		t.Fatalf("check-stack: %+v %v", report, err)
	}
}

func TestStockLinkWalk(t *testing.T) {
	resolved, via, data, ok := stockLink("config/crowdsec/selected", "hub/a/b/jump/../../../../passwd")
	if !ok || data || resolved != "config/crowdsec/passwd" || strings.Join(via, " ") !=
		"config/crowdsec config/crowdsec/hub config/crowdsec/hub/a config/crowdsec/hub/a/b config/crowdsec/hub/a/b/jump" {
		t.Fatalf("got %q via %q (data %v, ok %v)", resolved, via, data, ok)
	}
	for _, c := range [][2]string{
		{"config/crowdsec/x", "/etc"},
		{"config/crowdsec/x", "/etc/../etc/crowdsec/y"},
		{"config/crowdsec/x", "/etc/crowdsec/hub/../../y"},
		{"config/crowdsec/a/x", "../../crowdsec/y"},
	} {
		if _, _, _, ok := stockLink(c[0], c[1]); ok {
			t.Errorf("accepted %s -> %s", c[0], c[1])
		}
	}
	kinds := map[string]Entry{
		"config/crowdsec":       {Path: "config/crowdsec", Directory: true},
		"config/crowdsec/hub":   {Path: "config/crowdsec/hub", Directory: true},
		"config/crowdsec/hub/f": {Path: "config/crowdsec/hub/f"},
	}
	for _, e := range []Entry{
		{Path: "config/crowdsec/x", Link: "hub/f/"},           // a file passed as a folder
		{Path: "config/crowdsec/x", Link: "missing/../hub/f"}, // a folder not in the tree
		{Path: "config/crowdsec/x", Link: "hub/g"},            // a missing target
	} {
		if stockLinkOK(kinds, e) {
			t.Errorf("accepted %s -> %s", e.Path, e.Link)
		}
	}
	if !stockLinkOK(kinds, Entry{Path: "config/crowdsec/x", Link: "hub/f"}) {
		t.Error("refused a plain hub link")
	}
}

// walkArchive lays out a backup archive of the stock folders and nodes, with
// the manifest entries that describe it.
func walkArchive(t *testing.T, nodes []walkNode) ([]tarItem, []Entry) {
	t.Helper()
	var items []tarItem
	var entries []Entry
	seen := map[string]bool{}
	var add func(n walkNode)
	add = func(n walkNode) {
		if seen[n.name] {
			return
		}
		if parent := path.Dir(n.name); parent != "." {
			add(walkNode{name: parent})
		}
		seen[n.name] = true
		switch {
		case n.link != "":
			items = append(items, linkItem(n.name, n.link))
			entries = append(entries, Entry{Path: n.name, Mode: stockLinkMode, Link: n.link})
		case n.folder():
			items = append(items, dirItem(n.name))
			entries = append(entries, Entry{Path: n.name, Mode: 0o700, Directory: true})
		default:
			sum := sha256.Sum256([]byte(n.body))
			items = append(items, fileItem(n.name, n.body))
			entries = append(entries, Entry{Path: n.name, Size: int64(len(n.body)), Mode: 0o600, SHA256: hex.EncodeToString(sum[:])})
		}
	}
	add(walkNode{name: "config/crowdsec/hub"})
	for _, n := range nodes {
		add(n)
	}
	return items, entries
}

// walkStream is the remote stack stream of a good stack with the nodes in
// its CrowdSec folder.
func walkStream(t *testing.T, nodes []walkNode) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	write := func(h *tar.Header, body string) {
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range goodStack() {
		size := int64(len(e.body))
		if e.kind != tar.TypeReg {
			size = 0
		}
		write(&tar.Header{Name: e.name, Typeflag: e.kind, Mode: 0o644, Size: size}, e.body)
	}
	_, entries := walkArchive(t, nodes)
	for _, e := range entries {
		switch {
		case e.Path == "config":
		case e.Link != "":
			write(&tar.Header{Name: e.Path, Typeflag: tar.TypeSymlink, Linkname: e.Link, Mode: 0o777}, "")
		case e.Directory:
			write(&tar.Header{Name: e.Path + "/", Typeflag: tar.TypeDir, Mode: 0o755}, "")
		default:
			write(&tar.Header{Name: e.Path, Typeflag: tar.TypeReg, Mode: 0o644, Size: e.Size}, "decoy\n")
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
