//go:build linux

package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The links CrowdSec's stock image makes in a Pangolin installer's stack:
// cscli's hub links in config/crowdsec, and the start script's links to the
// data files the image ships in config/crowdsec/db.
var stockLinks = map[string]string{
	"config/crowdsec/parsers/s01-parse/sshd-logs.yaml": "/etc/crowdsec/hub/parsers/s01-parse/crowdsecurity/sshd-logs.yaml",
	"config/crowdsec/scenarios/http-probing.yaml":      "../hub/scenarios/crowdsecurity/http-probing.yaml",
	"config/crowdsec/collections":                      "/etc/crowdsec/hub/collections",
	"config/crowdsec/db/GeoLite2-City.mmdb":            "/staging/var/lib/crowdsec/data/GeoLite2-City.mmdb",
	"config/crowdsec/db/trace":                         "/staging/var/lib/crowdsec/data/trace",
}

func TestStockLinkRules(t *testing.T) {
	for name, target := range stockLinks {
		if _, _, _, ok := stockLink(name, target); !ok {
			t.Errorf("refused stock link %s -> %s", name, target)
		}
	}
	for name, c := range map[string]struct{ at, target string }{
		"outside the stack":          {"config/crowdsec/parsers/x", "/etc/passwd"},
		"config root itself":         {"config/crowdsec/x", "/etc/crowdsec"},
		"look-alike root":            {"config/crowdsec/x", "/etc/crowdsec-other/x"},
		"relative traversal":         {"config/crowdsec/parsers/x", "../../../../etc/hostname"},
		"traversal through the root": {"config/crowdsec/x", "/etc/crowdsec/../passwd"},
		"itself":                     {"config/crowdsec/x", "x"},
		"outside config/crowdsec":    {"config/traefik/x", "/etc/crowdsec/hub/x"},
		"stack root":                 {"docker-compose.yml", "config/crowdsec/x"},
		"staging database":           {"config/crowdsec/db/crowdsec.db", "/staging/var/lib/crowdsec/data/crowdsec.db"},
		"staging sidecar":            {"config/crowdsec/db/crowdsec.db-wal", "/staging/var/lib/crowdsec/data/crowdsec.db-wal"},
		"staging under another name": {"config/crowdsec/db/a.mmdb", "/staging/var/lib/crowdsec/data/b.mmdb"},
		"staging in a subfolder":     {"config/crowdsec/db/sub/a.txt", "/staging/var/lib/crowdsec/data/a.txt"},
		"staging from the config":    {"config/crowdsec/a.txt", "/staging/var/lib/crowdsec/data/a.txt"},
		"other staging folder":       {"config/crowdsec/db/a.txt", "/staging/etc/a.txt"},
		"data path in the container": {"config/crowdsec/x", "/var/lib/crowdsec/data/crowdsec.db"},
		"empty":                      {"config/crowdsec/x", ""},
		"control character":          {"config/crowdsec/x", "/etc/crowdsec/hub/\nx"},
		"invalid UTF-8":              {"config/crowdsec/x", "/etc/crowdsec/hub/\xff"},
		"too long":                   {"config/crowdsec/x", "/etc/crowdsec/hub/" + strings.Repeat("a", 90)},
	} {
		if _, _, _, ok := stockLink(c.at, c.target); ok {
			t.Errorf("%s: accepted %s -> %s", name, c.at, c.target)
		}
	}
}

// stockStack writes a stack whose CrowdSec folders hold the stock links.
func stockStack(t *testing.T) string {
	t.Helper()
	root := privateParent(t)
	for name, body := range map[string]string{
		"docker-compose.yml":          "services: {}\n",
		"config/config.yml":           "app: {}\n",
		"config/crowdsec/config.yaml": "api: {}\n",
		"config/crowdsec/hub/parsers/s01-parse/crowdsecurity/sshd-logs.yaml": "parser\n",
		"config/crowdsec/hub/scenarios/crowdsecurity/http-probing.yaml":      "scenario\n",
		"config/crowdsec/hub/collections/crowdsecurity/linux.yaml":           "collection\n",
		"config/crowdsec/db/crowdsec.db":                                     "decisions",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range stockLinks {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Skipf("cannot create symlink: %v", err)
		}
	}
	return root
}

// A backup of a stock CrowdSec stack keeps its links, says so with
// manifest version 2, and restores them as links with the same targets.
func TestBackupKeepsStockCrowdSecLinks(t *testing.T) {
	var buf bytes.Buffer
	m, err := Create(&buf, stockStack(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != ManifestVersionLinks {
		t.Fatalf("manifest version %d", m.Version)
	}
	if _, err := Verify(bytes.NewReader(buf.Bytes()), DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "restored")
	restored, err := Restore(bytes.NewReader(buf.Bytes()), dst, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if restored.Version != ManifestVersionLinks || len(restored.Entries) != len(m.Entries) {
		t.Fatalf("restored manifest %+v", restored)
	}
	for name, want := range stockLinks {
		if got, err := os.Readlink(filepath.Join(dst, filepath.FromSlash(name))); err != nil || got != want {
			t.Errorf("%s -> %q %v, want %q", name, got, err, want)
		}
	}
	if report, err := CheckStackOwner(dst, uint32(os.Geteuid())); err != nil || len(report.Unsafe) != 0 {
		t.Fatalf("check-stack calls stock links unsafe: %+v %v", report, err)
	}
	if _, err := ReviewStagedSource(context.Background(), stockStack(t), DefaultLimits(), false); err != nil {
		t.Fatalf("review refused stock links: %v", err)
	}
	if err := MatchPreparedRescue(context.Background(), dst, m, DefaultLimits()); err != nil {
		t.Fatalf("restored tree doesn't match its manifest: %v", err)
	}
}

// A backup without links still writes and reads version 1, as every older
// backup does.
func TestBackupWithoutLinksStaysVersion1(t *testing.T) {
	data, m := bundle(t)
	if m.Version != 1 {
		t.Fatalf("manifest version %d", m.Version)
	}
	if got, err := Verify(bytes.NewReader(data), DefaultLimits()); err != nil || got.Version != 1 {
		t.Fatalf("verify %+v %v", got, err)
	}
}

func TestBackupRefusesOtherLinks(t *testing.T) {
	for name, c := range map[string]struct{ at, target string }{
		"outside the stack":  {"config/crowdsec/parsers/passwd", "/etc/passwd"},
		"dangling hub link":  {"config/crowdsec/parsers/missing.yaml", "/etc/crowdsec/hub/missing.yaml"},
		"chained hub link":   {"config/crowdsec/parsers/chain.yaml", "/etc/crowdsec/parsers/s01-parse/sshd-logs.yaml"},
		"in Pangolin config": {"config/other.yml", "config.yml"},
		"at the stack root":  {"compose.link", "docker-compose.yml"},
	} {
		t.Run(name, func(t *testing.T) {
			root := stockStack(t)
			p := filepath.Join(root, filepath.FromSlash(c.at))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(c.target, p); err != nil {
				t.Fatal(err)
			}
			if _, err := Create(&bytes.Buffer{}, root, DefaultLimits()); !errors.Is(err, ErrUnsupportedLink) {
				t.Fatalf("create: %v", err)
			}
			if _, err := scanTreeManifest(context.Background(), root, DefaultLimits()); !errors.Is(err, ErrUnsupportedLink) {
				t.Fatalf("scan: %v", err)
			}
			if _, err := ReviewStagedSource(context.Background(), root, DefaultLimits(), false); !errors.Is(err, ErrUnsupportedLink) {
				t.Fatalf("review: %v", err)
			}
			if report, err := CheckStackOwner(root, uint32(os.Geteuid())); err != nil || len(report.Unsafe) != 1 || report.Unsafe[0] != c.at {
				t.Fatalf("check-stack: %+v %v", report, err)
			}
		})
	}
}

func linkItem(name, target string) tarItem {
	h := header(name, tar.TypeSymlink)
	h.Linkname, h.Mode = target, stockLinkMode
	return tarItem{h, nil}
}

func dirItem(name string) tarItem {
	h := header(name+"/", tar.TypeDir)
	h.Mode = 0700
	return tarItem{h, nil}
}

// A crafted archive never gets a link past the reader: not one outside the
// stock rules, not one whose target is missing, not one with a file below
// it, and not one under the wrong manifest version.
func TestReadRefusesCraftedLinks(t *testing.T) {
	dirs := []tarItem{dirItem("config"), dirItem("config/crowdsec"), dirItem("config/crowdsec/hub")}
	target := fileItem("config/crowdsec/hub/a.yaml", "x")
	sum := "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881"
	entries := []Entry{
		{Path: "config", Mode: 0700, Directory: true},
		{Path: "config/crowdsec", Mode: 0700, Directory: true},
		{Path: "config/crowdsec/hub", Mode: 0700, Directory: true},
		{Path: "config/crowdsec/hub/a.yaml", Size: 1, Mode: 0600, SHA256: sum},
	}
	link := Entry{Path: "config/crowdsec/a.yaml", Mode: stockLinkMode, Link: "/etc/crowdsec/hub/a.yaml"}
	good := append(append(append([]tarItem{}, dirs...), target), linkItem(link.Path, link.Link))
	goodEntries := append(append([]Entry{}, entries...), link)

	if _, err := Verify(archiveOf(t, append(good, manifestItem(t, Manifest{Version: 2, Entries: goodEntries})), nil), DefaultLimits()); err != nil {
		t.Fatalf("stock link refused: %v", err)
	}
	escape := Entry{Path: "config/crowdsec/passwd", Mode: stockLinkMode, Link: "/etc/passwd"}
	missing := Entry{Path: "config/crowdsec/b.yaml", Mode: stockLinkMode, Link: "/etc/crowdsec/hub/b.yaml"}
	below := fileItem("config/crowdsec/a.yaml/evil", "x")
	for name, c := range map[string]struct {
		items []tarItem
		want  string
	}{
		"link outside the rules": {append(append(append([]tarItem{}, dirs...), target), linkItem(escape.Path, escape.Link),
			manifestItem(t, Manifest{Version: 2, Entries: append(append([]Entry{}, entries...), escape)})), "links and special"},
		"dangling hub link": {append(append(append([]tarItem{}, dirs...), target), linkItem(missing.Path, missing.Link),
			manifestItem(t, Manifest{Version: 2, Entries: append(append([]Entry{}, entries...), missing)})), "links and special"},
		"file below a link":         {append(append([]tarItem{}, good...), below), "parent directory is missing"},
		"links under version 1":     {append(append([]tarItem{}, good...), manifestItem(t, Manifest{Version: 1, Entries: goodEntries})), "does not match"},
		"version 2 without links":   {append(append(append([]tarItem{}, dirs...), target), manifestItem(t, Manifest{Version: 2, Entries: entries})), "does not match"},
		"link with another mode":    {append(append(append([]tarItem{}, dirs...), target), tarItem{func() *tar.Header { h := linkItem(link.Path, link.Link).hdr; h.Mode = 0700; return h }(), nil}), "link header"},
		"manifest drops the target": {append(append([]tarItem{}, good...), manifestItem(t, Manifest{Version: 2, Entries: append(append([]Entry{}, entries[:3]...), link)})), "does not match"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Verify(archiveOf(t, c.items, nil), DefaultLimits())
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want %q", err, c.want)
			}
			dst := filepath.Join(t.TempDir(), "restored")
			if _, err := Restore(archiveOf(t, c.items, nil), dst, DefaultLimits()); err == nil {
				t.Fatal("restored")
			}
			if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("refused archive left %s: %v", dst, err)
			}
		})
	}
}

// The remote stack stream keeps CrowdSec's stock links and refuses any other.
func TestExtractStackFilesKeepsStockLinks(t *testing.T) {
	stream := func(extra ...tarEntry) []byte {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		entries := append(goodStack(),
			tarEntry{"config/crowdsec/", tar.TypeDir, ""},
			tarEntry{"config/crowdsec/hub/", tar.TypeDir, ""},
			tarEntry{"config/crowdsec/hub/a.yaml", tar.TypeReg, "x"},
			tarEntry{"config/crowdsec/db/", tar.TypeDir, ""},
		)
		for _, e := range append(entries, extra...) {
			h := &tar.Header{Name: e.name, Typeflag: e.kind, Mode: 0o644, Size: int64(len(e.body))}
			if e.kind == tar.TypeSymlink {
				h.Size, h.Linkname, h.Mode = 0, e.body, 0o777
			} else if e.kind != tar.TypeReg {
				h.Size = 0
			}
			if err := w.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			if e.kind == tar.TypeReg {
				if _, err := w.Write([]byte(e.body)); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	stage := stackStage(t)
	links := []tarEntry{
		{"config/crowdsec/a.yaml", tar.TypeSymlink, "/etc/crowdsec/hub/a.yaml"},
		{"config/crowdsec/db/GeoLite2-ASN.mmdb", tar.TypeSymlink, "/staging/var/lib/crowdsec/data/GeoLite2-ASN.mmdb"},
	}
	if err := ExtractStackFiles(context.Background(), bytes.NewReader(stream(links...)), stage, 1<<20, 40); err != nil {
		t.Fatal(err)
	}
	for _, l := range links {
		if got, err := os.Readlink(filepath.Join(stage, filepath.FromSlash(l.name))); err != nil || got != l.body {
			t.Errorf("%s -> %q %v", l.name, got, err)
		}
	}
	for name, bad := range map[string]tarEntry{
		"outside":        {"config/crowdsec/passwd", tar.TypeSymlink, "/etc/passwd"},
		"dangling":       {"config/crowdsec/b.yaml", tar.TypeSymlink, "/etc/crowdsec/hub/b.yaml"},
		"traefik":        {"config/traefik.yml", tar.TypeSymlink, "config.yml"},
		"staging rename": {"config/crowdsec/db/x.mmdb", tar.TypeSymlink, "/staging/var/lib/crowdsec/data/y.mmdb"},
	} {
		t.Run(name, func(t *testing.T) {
			stage := stackStage(t)
			err := ExtractStackFiles(context.Background(), bytes.NewReader(stream(bad)), stage, 1<<20, 40)
			if !errors.Is(err, ErrStackFiles) {
				t.Fatalf("accepted: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(stage, filepath.FromSlash(bad.name))); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("refused link was made: %v", err)
			}
		})
	}
}
