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

// F13: a connection from the destination itself (loopback here) is
// answered, but the listener reports that only it read the nonce.
func TestProofListenerReportsALocalReader(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	port := freePort(t)
	script := strings.Replace(ProveServiceAddress, `("0.0.0.0",443)`, `("127.0.0.1",`+strconv.Itoa(port)+`)`, 1)
	script = strings.Replace(script, "time.monotonic()+20", "time.monotonic()+2", 1)
	if script == ProveServiceAddress {
		t.Fatal("test could not move the listener off port 443")
	}
	nonce := strings.Repeat("ab", 32)
	cmd := exec.Command("sh", "-c", script)
	cmd.Stdin = strings.NewReader(nonce + "\n")
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var line string
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end) && line == ""; time.Sleep(50 * time.Millisecond) {
		if c, err := net.DialTimeout("tcp4", "127.0.0.1:"+strconv.Itoa(port), time.Second); err == nil {
			line, _ = bufio.NewReader(c).ReadString('\n')
			_ = c.Close()
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(line) != "pabu-proof "+nonce || strings.TrimSpace(out.String()) != "local" {
		t.Fatalf("answered %q, reported %q", line, out.String())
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
