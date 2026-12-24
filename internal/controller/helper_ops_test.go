package controller

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostops"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
)

// helperFacts is a host whose probe ran through the pabu-host helper.
var helperFacts = strings.Replace(readyHostFacts, "sudo=ok", "sudo=helper\nhelper=ok", 1)

const helperJob = "pabu-ABCDEFGHIJKLMNOPQRSTUVWXYZ"

func TestBackupStepsUseTheHelperByName(t *testing.T) {
	b := &remoteSource{Host: state.Host{StackPath: "/srv/pangolin"}, Helper: true, Sudo: true}
	prefix := "sudo -n " + hostops.HelperPath + " root "
	for script, want := range map[string]string{probeSQLite: "sqlite-probe", snapshotSQLite: "sqlite-snapshot"} {
		if got := b.python(script); got != prefix+want+" /srv/pangolin" {
			t.Fatalf("%s: %q", want, got)
		}
	}
	if got := b.stackFilesCommand(); got != prefix+"stack-files /srv/pangolin" {
		t.Fatalf("stack files %q", got)
	}
	b.Host.StackPath = "relative"
	if got := b.stackFilesCommand(); got != "false" {
		t.Fatalf("invalid folder produced %q", got)
	}
	// Without the helper the legacy commands stay exactly as they were.
	legacy := &remoteSource{Host: state.Host{StackPath: "/srv/pangolin"}}
	if got := legacy.stackFilesCommand(); !strings.HasPrefix(got, "sh -c 'cd /srv/pangolin && set -- docker-compose.yml config") {
		t.Fatalf("legacy %q", got)
	}
}

func TestUpgradeRunsThroughTheHelper(t *testing.T) {
	var command string
	server := newFakeSSH(t, func(cmd string, in io.Reader, out io.Writer) uint32 {
		switch {
		case cmd == hostcheck.Command():
			_, _ = io.WriteString(out, helperFacts)
			return 0
		case strings.HasPrefix(cmd, "sudo -n "+hostops.HelperPath+" root upgrade "):
			command = cmd
			if data, _ := io.ReadAll(in); len(data) != 0 {
				return 125 // the helper carries the script; nothing travels on stdin
			}
			_, _ = io.WriteString(out, helperJob+"\n")
			return 0
		}
		return 127
	})
	host := state.Host{ID: 4, Revision: 2, SSHUser: "pabu", HostKeyFingerprint: server.fingerprint}
	peer := enrollment{Address: server.addr.String(), SSHUser: "pabu", HostKeyFingerprint: server.fingerprint}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if got, _ := runUpgrade(ctx, host, peer, server.signer, "1.2.3", "1.2.4", helperJob); got != "updated" {
		t.Fatalf("got %s (ran %v)", got, server.ran())
	}
	if command != "sudo -n "+hostops.HelperPath+" root upgrade /opt/pangolin 1.2.3 1.2.4 "+helperJob {
		t.Fatalf("command %q", command)
	}
	// A value the helper would refuse stops before anything runs as root.
	if got, _ := runUpgrade(ctx, host, peer, server.signer, "1.2.3", "1.2.4", "pabu-short"); got != "preflight_failed" {
		t.Fatalf("invalid job id answered %s", got)
	}
}

func TestMoveStepsUseTheHelperWhenTheProbeDid(t *testing.T) {
	var last string
	src := newFakeSSH(t, func(cmd string, in io.Reader, out io.Writer) uint32 {
		last = cmd
		if cmd == hostcheck.Command() {
			_, _ = io.WriteString(out, helperFacts)
			return 0
		}
		if strings.HasPrefix(cmd, "sudo -n "+hostops.HelperPath+" root move-") {
			return 0
		}
		return 1
	})
	dstFacts := strings.NewReplacer("stack=present", "stack=absent").Replace(readyHostFacts)
	dst := newFakeSSH(t, probeAnswer(dstFacts))
	ctx := t.Context()
	hostFor := func(s *fakeSSH, id int64) state.Host {
		return state.Host{ID: id, Revision: 1, IP: s.addr.Addr().String(), SSHPort: s.addr.Port(), SSHUser: "pabu", HostKeyFingerprint: s.fingerprint}
	}
	sc, err := connectMove(ctx, hostFor(src, 1), src.signer)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sc.Close() }()
	dc, err := connectMove(ctx, hostFor(dst, 2), dst.signer)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dc.Close() }()
	sc.stack, dc.stack = "/opt/pangolin", "/opt/pangolin"
	e := &inventoryEndpoints{jobs: &operationHistory{}}
	_ = e.checkMovePair(ctx, movePlan{src: hostFor(src, 1), dst: hostFor(dst, 2)}, &sc, &dc)
	if !sc.helper || dc.helper {
		t.Fatalf("helper flags %v %v", sc.helper, dc.helper)
	}
	if err := sc.run(stopSource, nil, nil); err != nil || last != "sudo -n "+hostops.HelperPath+" root move-stop-source /opt/pangolin" {
		t.Fatalf("stop source %q %v", last, err)
	}
	before := len(src.ran())
	if err := sc.run("id", nil, nil); err == nil || len(src.ran()) != before {
		t.Fatal("a script the helper does not carry was sent")
	}
	sc.stack = "relative"
	if err := sc.run(stopSource, nil, nil); err == nil || len(src.ran()) != before {
		t.Fatal("an invalid folder was sent")
	}
}
