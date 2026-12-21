package dnsobserve

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"
)

type resolveFunc func(context.Context, string, string) ([]netip.Addr, error)

func (f resolveFunc) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return f(ctx, network, host)
}

func TestObservation(t *testing.T) {
	target := netip.MustParseAddr("9.9.9.9")
	other := netip.MustParseAddr("1.1.1.1")
	for _, c := range []struct {
		name    string
		ips     []netip.Addr
		err     error
		want    string
		answers []string
	}{
		{"match with repeated RR", []netip.Addr{target, target}, nil, "match", []string{"9.9.9.9"}},
		{"different", []netip.Addr{other}, nil, "different", []string{"1.1.1.1"}},
		{"split", []netip.Addr{target, other}, nil, "multiple", []string{"1.1.1.1", "9.9.9.9"}},
		{"empty", nil, nil, "not_found", nil},
		{"NXDOMAIN", nil, &net.DNSError{IsNotFound: true}, "not_found", nil},
		{"timeout", nil, &net.DNSError{IsNotFound: true, IsTimeout: true}, "", nil},
		{"transport failure", nil, errors.New("private detail"), "", nil},
		{"other family", []netip.Addr{netip.IPv6Loopback()}, nil, "", nil},
		{"over limit", make([]netip.Addr, 33), nil, "", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := resolveFunc(func(ctx context.Context, family, name string) ([]netip.Addr, error) {
				if family != "ip4" || name != "gateway.example.net." {
					t.Fatalf("unexpected lookup: %s %s", family, name)
				}
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 3*time.Second {
					t.Fatal("lookup deadline invalid")
				}
				return c.ips, c.err
			})
			got, err := Check(t.Context(), f, "Gateway.example.net.", target)
			if c.want == "" {
				if !errors.Is(err, errLookup) {
					t.Fatalf("expected redacted lookup error, got %v", err)
				}
				return
			}
			if err != nil || got.Status != c.want || got.ExpectedIP != target.String() || got.Answers == nil || !slices.Equal(got.Answers, c.answers) {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}
func TestRejectWithoutLookup(t *testing.T) {
	f := resolveFunc(func(context.Context, string, string) ([]netip.Addr, error) {
		t.Fatal("unexpected external resolution")
		return nil, nil
	})
	target := netip.MustParseAddr("9.9.9.9")
	for _, name := range []string{"localhost", "admin.local", "demo.internal", "*.example.net", "example.net/", "metadata.google.internal", "foo..net"} {
		if _, err := Check(t.Context(), f, name, target); !errors.Is(err, errInput) {
			t.Fatalf("invalid name accepted: %s", name)
		}
	}
	for _, ip := range []string{"127.0.0.1", "169.254.169.254", "10.1.2.3", "100.64.0.1", "192.0.2.1", "2001:db8::1", "fe80::1%eth0", "::ffff:9.9.9.9"} {
		if _, err := Check(t.Context(), f, "gateway.example.net", netip.MustParseAddr(ip)); !errors.Is(err, errInput) {
			t.Fatalf("invalid address accepted: %s", ip)
		}
	}
}
func TestIPv6(t *testing.T) {
	target := netip.MustParseAddr("2606:4700:4700::1111")
	f := resolveFunc(func(_ context.Context, family, name string) ([]netip.Addr, error) {
		if family != "ip6" || name != "gateway.example.net." {
			t.Fatal("unexpected lookup")
		}
		return []netip.Addr{target}, nil
	})
	if got, err := Check(t.Context(), f, "gateway.example.net", target); err != nil || got.Status != "match" {
		t.Fatalf("got %+v, %v", got, err)
	}
}
