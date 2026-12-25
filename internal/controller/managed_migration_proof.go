package controller

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"strings"
	"time"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostops"
)

const proveServiceAddress = hostops.ProveServiceAddress

// proofWindow is how long the controller keeps trying to read the nonce back.
// The destination's listener stays open for 20 seconds.
const proofWindow = 15 * time.Second

// proofCleanup is how long the controller waits, after reading the nonce, for
// the destination's 20-second listener to exit. Tests shorten it.
var proofCleanup = 30 * time.Second

// answerProof reads the line a host's address answers on port 443. Tests
// replace it.
var answerProof = readProof

func readProof(ctx context.Context, ip string) string {
	return readProofAt(ctx, net.JoinHostPort(ip, "443"))
}

func readProofAt(ctx context.Context, addr string) string {
	conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp4", addr)
	if err != nil {
		return ""
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(&limitedConn{conn, 128}).ReadString('\n')
	if err != nil {
		return ""
	}
	return strings.TrimSpace(line)
}

type limitedConn struct {
	net.Conn
	left int
}

func (c *limitedConn) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, net.ErrClosed
	}
	if len(p) > c.left {
		p = p[:c.left]
	}
	n, err := c.Conn.Read(p)
	c.left -= n
	return n, err
}

// serviceListening reports whether anything still accepts TCP on port 443 of
// a host's public address. Tests replace it.
var serviceListening = func(ctx context.Context, ip string) bool {
	return listeningAt(ctx, net.JoinHostPort(ip, "443"))
}

func listeningAt(ctx context.Context, addr string) bool {
	conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp4", addr)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// proveDestination shows that the destination's public IPv4 reaches the host
// behind its pinned SSH key. The controller sends a fresh nonce over SSH, the
// destination answers it on port 443, and the controller must read the same
// nonce back from the public address. A typo, another VPS or a stale address
// cannot answer, so DNS is never pointed at an address the move did not prove.
func (p movePlan) proveDestination(ctx context.Context, dst moveHost) bool {
	if p.answer == nil {
		return false
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return false
	}
	nonce := hex.EncodeToString(raw[:])
	want := "pabu-proof " + nonce
	ctx, cancel := context.WithTimeout(ctx, proofWindow)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		var out moveBuffer
		done <- dst.run(proveServiceAddress, strings.NewReader(nonce+"\n"), &out)
	}()
	for {
		if p.answer(ctx, p.dstIP) == want {
			// The listener exits by itself after 20 seconds. Wait a little
			// longer than that, but no more: a session that never reports
			// completion must not hold the move until the job's deadline.
			select {
			case err := <-done:
				return err == nil
			case <-time.After(proofCleanup):
				return false
			}
		}
		select {
		case err := <-done:
			// The listener ended or never started: nothing more can answer.
			return err == nil && p.answer(ctx, p.dstIP) == want
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// sourceWentDark checks that the source's public IPv4 stopped accepting
// connections after its services stopped. If it still answers, the stopped
// machine is not the one serving the public names, so the move must not
// continue.
func (p movePlan) sourceWentDark(ctx context.Context) bool {
	if p.listening == nil {
		return false
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if !p.listening(ctx, p.srcIP) {
			// A cancelled dial also reads as not listening, so only a live
			// context proves the source went dark.
			return ctx.Err() == nil
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Second):
		}
	}
}
