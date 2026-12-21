// Package hostprobe reports the ports and free space of the enrolled Linux stack.
// It does not dial, start, or reconfigure anything.
package hostprobe

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const Protocol = "pabu-host-v1"

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

type Port struct {
	Protocol string `json:"protocol"`
	Number   uint16 `json:"port"`
}

type Enrollment struct {
	Project   string `json:"project"`
	Directory string `json:"directory"`
	Ports     []Port `json:"ports"`
}

type PortStatus struct {
	Port
	Busy  bool   `json:"busy"`
	State string `json:"state,omitempty"` // listener_seen | no_listener_seen | unknown_forwarding
}

type Report struct {
	Version   int          `json:"version"`
	Project   string       `json:"project"`
	FreeBytes uint64       `json:"freeBytes"`
	Ports     []PortStatus `json:"ports"`
}

func ParseEnrollment(source io.Reader) (Enrollment, error) {
	const limit = 12 << 10
	payload, err := io.ReadAll(io.LimitReader(source, limit+1))
	if err != nil {
		return Enrollment{}, fmt.Errorf("read enrollment: %w", err)
	}
	if len(payload) > limit {
		return Enrollment{}, errors.New("enrollment too large")
	}
	dec := json.NewDecoder(strings.NewReader(string(payload)))
	dec.DisallowUnknownFields()
	var e Enrollment
	if err := dec.Decode(&e); err != nil {
		return Enrollment{}, errors.New("invalid enrollment JSON")
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return Enrollment{}, errors.New("trailing enrollment data")
	}
	if !projectName.MatchString(e.Project) || e.Ports == nil || len(e.Ports) > 64 ||
		!filepath.IsAbs(e.Directory) || filepath.Clean(e.Directory) != e.Directory || e.Directory == "/" ||
		strings.ContainsAny(e.Directory, "\x00\n\r") {
		return Enrollment{}, errors.New("invalid project, directory, or port list")
	}
	unique := make(map[Port]bool, len(e.Ports))
	for _, p := range e.Ports {
		if (p.Protocol != "tcp" && p.Protocol != "udp") || p.Number == 0 || unique[p] {
			return Enrollment{}, errors.New("invalid or duplicate enrolled port")
		}
		unique[p] = true
	}
	return e, nil
}

// checkSockets reads one procfs TCP or UDP table and sets only enumerated ports.
func checkSockets(src io.Reader, protocol string, wanted map[Port]bool) error {
	scanner := bufio.NewScanner(src)
	const maxRows = 262144
	if !scanner.Scan() || !strings.Contains(scanner.Text(), "local_address") {
		return errors.New("invalid Linux socket table header")
	}
	for row := 0; scanner.Scan(); row++ {
		if row >= maxRows {
			return errors.New("socket table exceeded the preflight limit")
		}
		columns := strings.Fields(scanner.Text())
		if len(columns) < 4 {
			return errors.New("invalid Linux socket table row")
		}
		if protocol == "tcp" && columns[3] != "0A" {
			continue
		}
		_, hexPort, ok := strings.Cut(columns[1], ":")
		if !ok || len(hexPort) != 4 {
			return errors.New("invalid Linux socket port")
		}
		number, err := strconv.ParseUint(hexPort, 16, 16)
		if err != nil {
			return errors.New("invalid Linux socket port")
		}
		p := Port{protocol, uint16(number)}
		if _, exists := wanted[p]; exists {
			wanted[p] = true
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read Linux socket table: %w", err)
	}
	return nil
}
