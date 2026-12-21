//go:build linux

package hostprobe

import (
	"errors"
	"io"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestDetectDeclaredPorts(t *testing.T) {
	enrollment, err := ParseEnrollment(strings.NewReader(`{"project":"pangolin-demo","directory":"/var/lib/pangolin","ports":[{"protocol":"tcp","port":443},{"protocol":"tcp","port":80},{"protocol":"udp","port":51820}]}`))
	if err != nil {
		t.Fatal(err)
	}
	header := "sl  local_address  rem_address   st\n"
	tests := map[string]string{
		"/proc/net/tcp": header + "0: 00000000:01BB 00000000:0000 0A\n1: 00000000:0050 00000000:1111 01\n",
		"/proc/net/udp": header + "0: 00000000:CA6C 00000000:0000 07\n1: 00000000:0035 00000000:0000 07\n",
	}
	report, err := detect(enrollment, 1024, func(path string) (io.ReadCloser, error) {
		if table, ok := tests[path]; ok {
			return io.NopCloser(strings.NewReader(table)), nil
		}
		return nil, os.ErrNotExist
	})
	if err != nil {
		t.Fatal(err)
	}
	want := Report{Version: 1, Project: "pangolin-demo", FreeBytes: 1024, Ports: []PortStatus{
		{Port{"tcp", 443}, true, "listener_seen"}, {Port{"tcp", 80}, false, "no_listener_seen"}, {Port{"udp", 51820}, true, "listener_seen"},
	}}
	if !reflect.DeepEqual(report, want) {
		t.Fatalf("got %+v; want %+v", report, want)
	}
}

func TestEnvelopeValidation(t *testing.T) {
	for _, data := range []string{
		`{"project":"bad project","directory":"/srv/pangolin","ports":[]}`,
		`{"project":"pangolin","directory":"relative","ports":[]}`,
		`{"project":"pangolin","directory":"/srv/pangolin","ports":null}`,
		`{"project":"pangolin","directory":"/srv/pangolin","ports":[{"protocol":"tcp","port":0}]}`,
		`{"project":"pangolin","directory":"/srv/pangolin","ports":[{"protocol":"icmp","port":1}]}`,
		`{"project":"pangolin","directory":"/srv/pangolin","ports":[{"protocol":"tcp","port":80},{"protocol":"tcp","port":80}]}`,
		`{"project":"pangolin","directory":"/srv/pangolin","ports":[]}{}`,
		strings.Repeat(" ", 13<<10),
	} {
		if _, err := ParseEnrollment(strings.NewReader(data)); err == nil {
			t.Fatalf("accepted invalid enrollment")
		}
	}
}

func TestProbeFailsClosed(t *testing.T) {
	if _, err := EnrolledReport("unknown"); err == nil {
		t.Fatal("unexpected SSH command accepted")
	}
	e := Enrollment{Project: "p", Directory: "/srv/p", Ports: []Port{{"tcp", 80}}}
	if _, err := detect(e, 1, func(string) (io.ReadCloser, error) { return nil, os.ErrNotExist }); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing IPv4 table accepted: %v", err)
	}
	for _, table := range []string{"unexpected header", "local_address\ninvalid", "local_address\n0: XYZ:00ZZ 0000 0A"} {
		if err := checkSockets(strings.NewReader(table), "tcp", map[Port]bool{{"tcp", 80}: false}); err == nil {
			t.Fatal("accepted a broken socket table")
		}
	}
}

func TestProbeSeesOnlyDeclaredLocalListener(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
	}()
	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatal("listener is not TCP")
	}
	port := Port{"tcp", uint16(addr.Port)}
	e := Enrollment{Project: "pangolin-lab", Directory: "/tmp", Ports: []Port{port}}
	report, err := detect(e, 10, func(path string) (io.ReadCloser, error) { return os.Open(path) })
	if err != nil {
		t.Fatal(err)
	}
	want := []PortStatus{{Port: port, Busy: true, State: "listener_seen"}}
	if !reflect.DeepEqual(report.Ports, want) {
		t.Fatalf("expected only own declared listener, got %+v", report.Ports)
	}
}
