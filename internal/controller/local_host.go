package controller

import (
	"context"
	"net"
	"net/netip"
	"time"
)

// localHostName is Docker's name for the machine that runs this container.
// compose.yml maps it with extra_hosts, and Docker Desktop provides it itself.
const localHostName = "host.docker.internal"

// lookupLocalHost is replaced in tests.
var lookupLocalHost = func(ctx context.Context) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return net.DefaultResolver.LookupNetIP(ctx, "ip", localHostName)
}

// localHostAddress returns the address this container reaches its own host
// at, so a Pangolin running on the same machine can be added over SSH. It
// prefers IPv4 and returns "" when Docker doesn't provide the name.
func localHostAddress(ctx context.Context) string {
	addrs, err := lookupLocalHost(ctx)
	if err != nil {
		return ""
	}
	var v6 string
	for _, addr := range addrs {
		addr = addr.Unmap()
		if !allowedSSHAddress(addr) {
			continue
		}
		if addr.Is4() {
			return addr.String()
		}
		if v6 == "" {
			v6 = addr.String()
		}
	}
	return v6
}
