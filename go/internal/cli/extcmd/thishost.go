package extcmd

import (
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
)

// OnThisHost says whether an address is of a page that this computer serves: one of its
// own names or addresses, or the loopback.
func OnThisHost(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	name := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return true
	}
	if ip, err := netip.ParseAddr(name); err == nil {
		if ip = ip.Unmap().WithZone(""); ip.IsLoopback() || ip.IsUnspecified() {
			return true
		}
		own, _ := net.InterfaceAddrs()
		for _, a := range own {
			if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Unmap() == ip {
				return true
			}
		}
		return false
	}
	host, err := os.Hostname()
	if err != nil || host == "" {
		return false
	}
	short, _, _ := strings.Cut(strings.ToLower(host), ".")
	return name == strings.ToLower(host) || name == short || name == short+".local"
}
