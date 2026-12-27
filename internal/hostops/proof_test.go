package hostops

import (
	"bufio"
	"errors"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

// proofListener starts the proof listener on a free port of bind, for two
// seconds, counting outside readers on selected. The test may only use
// loopback, so the selected address need not be public, and every reader
// counts as outside when everyOutside is set.
func proofListener(t *testing.T, bind, selected string, everyOutside bool) (port string, report func() string) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	port = strconv.Itoa(freePort(t))
	patches := [][2]string{
		{`("0.0.0.0",443)`, `("` + bind + `",` + port + `)`},
		{"time.monotonic()+20", "time.monotonic()+2"},
		{"if not selected.is_global: sys.exit(2)\n", ""},
	}
	if everyOutside {
		patches = append(patches, [2]string{"def outside(ip):\n", "def outside(ip):\n    return True\n"})
	}
	script := ProveServiceAddress
	for _, p := range patches {
		if !strings.Contains(script, p[0]) {
			t.Fatalf("test could not adapt the listener: %q", p[0])
		}
		script = strings.Replace(script, p[0], p[1], 1)
	}
	cmd := exec.Command("sh", "-c", script)
	cmd.Stdin = strings.NewReader(selected + " " + proofNonce + "\n")
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return port, func() string {
		if err := cmd.Wait(); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out.String())
	}
}

var proofNonce = strings.Repeat("ab", 32)

// readProofLine reads the listener's answer at addr, retrying while it starts.
func readProofLine(addr string) string {
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if c, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
			line, _ := bufio.NewReader(c).ReadString('\n')
			_ = c.Close()
			if line != "" {
				return strings.TrimSpace(line)
			}
		}
	}
	return ""
}

// F13: a connection from the destination itself (loopback here) is
// answered, but the listener reports that only it read the nonce.
func TestProofListenerReportsALocalReader(t *testing.T) {
	port, report := proofListener(t, "127.0.0.1", "127.0.0.1", false)
	line := readProofLine("127.0.0.1:" + port)
	if got := report(); line != "pabu-proof "+proofNonce || got != "local" {
		t.Fatalf("answered %q, reported %q", line, got)
	}
}

// An outside reader proves the selected address only when it connected to
// that address. One that reached another address of the host proves nothing
// about the selected one, so the listener still reports "local".
func TestProofListenerCountsOnlyTheSelectedAddress(t *testing.T) {
	for name, tc := range map[string]struct {
		via, want string
	}{
		"another address":      {"127.0.0.3", "local"},
		"the selected address": {"127.0.0.2", "outside"},
	} {
		t.Run(name, func(t *testing.T) {
			port, report := proofListener(t, "0.0.0.0", "127.0.0.2", true)
			line := readProofLine(tc.via + ":" + port)
			if got := report(); line != "pabu-proof "+proofNonce || got != tc.want {
				t.Fatalf("answered %q, reported %q, want %q", line, got, tc.want)
			}
		})
	}
}

// The listener refuses input without the selected public IPv4 ahead of the
// nonce, so an old controller that sends only the nonce fails closed.
func TestProofListenerRefusesBadInput(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	for _, in := range []string{
		proofNonce,
		proofNonce + " 9.9.9.9",
		"10.0.0.2 " + proofNonce,
		"127.0.0.1 " + proofNonce,
		"9.9.9.9; " + proofNonce,
		"9.9.9.9 " + proofNonce + " extra",
		"9.9.9.9 " + strings.ToUpper(proofNonce),
		"",
	} {
		cmd := exec.Command("sh", "-c", ProveServiceAddress)
		cmd.Stdin = strings.NewReader(in + "\n")
		var exit *exec.ExitError
		if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 2 {
			t.Fatalf("input %q: %v, want exit 2", in, err)
		}
	}
}

// The source's peer read refuses an address that isn't public, and reads
// the first proof line from one that answers.
func TestPeerProofReadsTheNonce(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	cmd := exec.Command("sh", "-c", ReadPeerProof)
	cmd.Stdin = strings.NewReader("127.0.0.1\n")
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Fatalf("loopback peer read: %v, want exit 2", err)
	}
	for _, bad := range []string{"9.9.9.9; id", "::1", ""} {
		cmd := exec.Command("sh", "-c", ReadPeerProof)
		cmd.Stdin = strings.NewReader(bad + "\n")
		if err := cmd.Run(); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("pabu-proof " + strings.Repeat("cd", 32) + "\n"))
			_ = c.Close()
		}
	}()
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	script := strings.Replace(ReadPeerProof, "if not ip.is_global: sys.exit(2)\n", "", 1)
	script = strings.Replace(script, "(str(ip),443)", "(str(ip),"+port+")", 1)
	cmd = exec.Command("sh", "-c", script)
	cmd.Stdin = strings.NewReader("127.0.0.1\n")
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "pabu-proof "+strings.Repeat("cd", 32) {
		t.Fatalf("peer read %q %v", out, err)
	}
}
