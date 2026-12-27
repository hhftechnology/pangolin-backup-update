//go:build linux

package backup

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
)

// The host probe and the pre-update snapshot judge links with a Python copy
// of stockLink. They must agree with it on every case, or a host check could
// pass a stack whose backup then fails, or the other way round.
func TestPythonStockLinkMatchesGo(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	program := hostcheck.StockConfigLinksProgram
	begin, end := strings.Index(program, "# stock-links:begin"), strings.Index(program, "# stock-links:end")
	if begin < 0 || end < begin {
		t.Fatal("the probe has no stock-links block")
	}
	cases := [][2]string{}
	for name, target := range stockLinks {
		cases = append(cases, [2]string{name, target})
	}
	cases = append(cases, [][2]string{
		{"config/crowdsec/parsers/x", "/etc/passwd"},
		{"config/crowdsec/x", "/etc/crowdsec"},
		{"config/crowdsec/x", "/etc/crowdsec/"},
		{"config/crowdsec/x", "//etc/crowdsec/hub/x"},
		{"config/crowdsec/x", "/etc/crowdsec/./hub//x/"},
		{"config/crowdsec/x", "/etc/crowdsec/../passwd"},
		{"config/crowdsec/x", "/etc/crowdsec-other/x"},
		{"config/crowdsec/a/x", "../hub/x"},
		{"config/crowdsec/a/x", "../../x"},
		{"config/crowdsec/a/x", "./y"},
		{"config/crowdsec/x", "x"},
		{"config/crowdsec/x", "x/../x"},
		{"config/traefik/x", "/etc/crowdsec/hub/x"},
		{"config/crowdsec/db/crowdsec.db", "/staging/var/lib/crowdsec/data/crowdsec.db"},
		{"config/crowdsec/db/a.mmdb", "/staging/var/lib/crowdsec/data/b.mmdb"},
		{"config/crowdsec/db/sub/a.txt", "/staging/var/lib/crowdsec/data/a.txt"},
		{"config/crowdsec/a.txt", "/staging/var/lib/crowdsec/data/a.txt"},
		{"config/crowdsec/db/a.txt", "/staging/var/lib/crowdsec/data/../data/a.txt"},
		{"config/crowdsec/x", ""},
		{"config/crowdsec/x", "/etc/crowdsec/hub/\nx"},
		{"config/crowdsec/x", "/etc/crowdsec/hub/\u0085x"},
		{"config/crowdsec/x", "/etc/crowdsec/hub/" + strings.Repeat("a", 82)},
		{"config/crowdsec/x", "/etc/crowdsec/hub/" + strings.Repeat("a", 83)},
		{"config/crowdsec/x", "/etc/crowdsec/hub/é" + strings.Repeat("a", 80)},
		{"config/crowdsec/selected", "hub/a/b/jump/../../../../passwd"},
		{"config/crowdsec/leak.txt", "hub/jump/../../secret.txt"},
		{"config/crowdsec/x", "/etc/crowdsec/hub/jump/../../y"},
		{"config/crowdsec/x", "/etc/../etc/crowdsec/y"},
		{"config/crowdsec/x", "/etc"},
		{"config/crowdsec/x", "hub/"},
		{"config/crowdsec/a/x", "../../crowdsec/y"},
	}...)
	in, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	driver := "import json,os,posixpath,stat,sys\n" + program[begin:end] +
		"\nprint(json.dumps([stock_link(r, l) for r, l in json.load(sys.stdin)]))\n"
	cmd := exec.Command("python3", "-I", "-c", driver)
	cmd.Stdin = strings.NewReader(string(in))
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var got []*pyLink
	if err := json.Unmarshal(out, &got); err != nil || len(got) != len(cases) {
		t.Fatalf("python answered %s: %v", out, err)
	}
	for i, c := range cases {
		resolved, via, data, ok := stockLink(c[0], c[1])
		var want *pyLink
		switch {
		case !ok:
		case data:
			want = &pyLink{}
		default:
			want = &pyLink{resolved, via}
		}
		if (want == nil) != (got[i] == nil) || (want != nil && (want.resolved != got[i].resolved || !slices.Equal(want.via, got[i].via))) {
			t.Errorf("%s -> %q: Go %v, Python %v", c[0], c[1], deref(want), deref(got[i]))
		}
	}
}

// pyLink is the Python stock_link's answer: the path a hub link resolves to
// and the folders on the way, or nothing for a data link.
type pyLink struct {
	resolved string
	via      []string
}

func (l *pyLink) UnmarshalJSON(b []byte) error {
	var pair []json.RawMessage
	if err := json.Unmarshal(b, &pair); err != nil || len(pair) != 2 {
		return fmt.Errorf("not a pair: %s", b)
	}
	if err := json.Unmarshal(pair[0], &l.resolved); err != nil {
		return err
	}
	return json.Unmarshal(pair[1], &l.via)
}

func deref(l *pyLink) string {
	if l == nil {
		return "<refused>"
	}
	return fmt.Sprintf("%q via %q", l.resolved, l.via)
}
