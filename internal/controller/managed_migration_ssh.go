package controller

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
	"github.com/hhftechnology/pangolin-backup-update/internal/hostops"
	"github.com/hhftechnology/pangolin-backup-update/internal/state"
	"golang.org/x/crypto/ssh"
)

// moveSSH runs the move's fixed scripts. stack is the validated Pangolin
// folder, the same on both hosts; it reaches the scripts as S, P and N.
type moveSSH struct {
	*ssh.Client
	stack string
	// helper runs each script by name through the pabu-host helper.
	helper bool
}

// dialMove opens the pinned SSH session for a move. Tests replace it to reach
// in-process hosts.
var dialMove = connectMove

func connectMove(ctx context.Context, h state.Host, signer ssh.Signer) (moveSSH, error) {
	addr := net.JoinHostPort(h.IP, strconv.Itoa(int(h.SSHPort)))
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return moveSSH{}, err
	}
	context.AfterFunc(ctx, func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	alg := ssh.SupportedAlgorithms()
	c, ch, req, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		Config: ssh.Config{KeyExchanges: alg.KeyExchanges, Ciphers: alg.Ciphers, MACs: alg.MACs},
		User:   h.SSHUser, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}, HostKeyAlgorithms: alg.HostKeys,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			if ssh.FingerprintSHA256(k) != h.HostKeyFingerprint {
				return errors.New("SSH identity changed")
			}
			return nil
		},
	})
	if err != nil {
		_ = conn.Close()
		return moveSSH{}, err
	}
	_ = conn.SetDeadline(time.Time{})
	return moveSSH{Client: ssh.NewClient(c, ch, req)}, nil
}

type moveHost interface {
	run(string, io.Reader, io.Writer) error
}

func (h moveSSH) run(script string, in io.Reader, out io.Writer) error {
	s, err := h.NewSession()
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()
	s.Stdin = in
	s.Stdout = out
	if h.helper {
		// The helper carries the same scripts and takes only their name.
		name, ok := hostops.MoveOperation(script)
		if !ok {
			return errors.New("not a fixed move step")
		}
		command, err := hostops.Invocation(name, h.stack)
		if err != nil {
			return err
		}
		return s.Run(command)
	}
	// Scripts are fixed constants. Only the validated stack folder, made of
	// letters, digits, dots, dashes and underscores, enters them.
	return s.Run("sudo -n bash -euo pipefail -c '" + strings.ReplaceAll(stackVars(h.stack)+"umask 077\n"+script, "'", "'\"'\"'") + "'")
}

// stackVars defines S (the stack folder), P (its parent) and N (its name).
func stackVars(stack string) string {
	if !hostcheck.ValidStackPath(stack) {
		stack = hostcheck.DefaultStack
	}
	parent := hostcheck.StackParent(stack)
	return "S=" + stack + " P=" + parent + " N=" + stack[len(parent)+1:] + "\nexport S P N\n"
}

const (
	sourceCheck      = hostops.SourceCheck
	destinationCheck = hostops.DestinationCheck
	sourceStopped    = hostops.SourceStopped
	stopSource       = hostops.StopSource
	backupSource     = hostops.BackupSource
	readBackup       = hostops.ReadBackup
	receiveBackup    = hostops.ReceiveBackup
	installBackup    = hostops.InstallBackup
	startDestination = hostops.StartDestination
	restartSource    = hostops.RestartSource
)

type moveBuffer struct{ bytes.Buffer }

func (b *moveBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 256 {
		return 0, errors.New("unexpected remote output")
	}
	return b.Buffer.Write(p)
}

func measureMove(h moveHost, command string) int64 {
	var b moveBuffer
	if h.run(command, nil, &b) != nil {
		return -1
	}
	n, err := strconv.ParseInt(strings.TrimSpace(b.String()), 10, 64)
	if err != nil {
		return -1
	}
	return n
}

func copyMove(src, dst moveHost) bool {
	var from, to moveBuffer
	if src.run(backupSource, nil, &from) != nil || !isRetentionDigest(strings.TrimSpace(from.String())) {
		return false
	}
	pipe, out := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := src.run(readBackup, nil, out)
		_ = out.CloseWithError(err)
		done <- err
	}()
	err := dst.run(receiveBackup, pipe, &to)
	_ = pipe.Close()
	return <-done == nil && err == nil && from.String() == to.String() && dst.run(installBackup, nil, nil) == nil
}
