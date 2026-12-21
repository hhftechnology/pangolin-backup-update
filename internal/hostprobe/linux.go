//go:build linux

package hostprobe

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"syscall"
)

const EnrollmentPath = "/etc/pabu-host.json"

// EnrolledReport accepts only the fixed SSH request. The enrollment is an
// operator-owned file in /etc. The helper never invokes a shell or uses sudo.
func EnrolledReport(request string) (Report, error) {
	if request != Protocol {
		return Report{}, errors.New("unsupported host request")
	}
	fd, err := syscall.Open(EnrollmentPath, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Report{}, fmt.Errorf("open host enrollment: %w", err)
	}
	f := os.NewFile(uintptr(fd), EnrollmentPath)
	return enrolledReport(f)
}

func enrolledReport(f *os.File) (_ Report, resultErr error) {
	defer func() {
		if err := f.Close(); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("close host enrollment: %w", err))
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return Report{}, fmt.Errorf("inspect host enrollment: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || stat.Uid != 0 || info.Mode().Perm()&0022 != 0 {
		return Report{}, errors.New("host enrollment must be a root-owned regular file that other users cannot write")
	}
	e, err := ParseEnrollment(f)
	if err != nil {
		return Report{}, err
	}
	fd, err := syscall.Open(e.Directory, syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return Report{}, fmt.Errorf("open enrolled storage directory: %w", err)
	}
	var fs syscall.Statfs_t
	if err := errors.Join(syscall.Fstatfs(fd, &fs), syscall.Close(fd)); err != nil {
		return Report{}, fmt.Errorf("check enrolled storage: %w", err)
	}
	block := fs.Frsize
	if block <= 0 {
		block = fs.Bsize
	}
	if block <= 0 || fs.Bavail > math.MaxUint64/uint64(block) {
		return Report{}, errors.New("invalid enrolled filesystem size")
	}
	return detect(e, fs.Bavail*uint64(block), func(path string) (io.ReadCloser, error) { return os.Open(path) })
}

func detect(e Enrollment, bytes uint64, open func(string) (io.ReadCloser, error)) (Report, error) {
	report := Report{Version: 1, Project: e.Project, FreeBytes: bytes, Ports: []PortStatus{}}
	wanted := make(map[Port]bool, len(e.Ports))
	protocols := map[string]bool{}
	for _, p := range e.Ports {
		wanted[p] = false
		protocols[p.Protocol] = true
	}
	for _, protocol := range []string{"tcp", "udp"} {
		if !protocols[protocol] {
			continue
		}
		for _, suffix := range []string{"", "6"} {
			f, err := open("/proc/net/" + protocol + suffix)
			if suffix == "6" && errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return Report{}, fmt.Errorf("open enrolled %s socket table: %w", protocol, err)
			}
			if err := errors.Join(checkSockets(f, protocol, wanted), f.Close()); err != nil {
				return Report{}, err
			}
		}
	}
	for _, p := range e.Ports {
		busy := wanted[p]
		state := "no_listener_seen"
		if busy {
			state = "listener_seen"
		}
		report.Ports = append(report.Ports, PortStatus{Port: p, Busy: busy, State: state})
	}
	return report, nil
}
