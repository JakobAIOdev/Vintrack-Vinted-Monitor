package proxy

import (
	"net/netip"
	"strings"
)

// nonPublicPrefixes are special-purpose ranges that netip's predicates do not
// cover: CGNAT, IETF protocol assignments, documentation, benchmarking,
// reserved space, NAT64 and IPv6 unique-local/documentation ranges.
var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("fc00::/7"),
}

var nonPublicHostSuffixes = []string{
	".local",
	".localhost",
	".internal",
	".lan",
	".home.arpa",
}

// IsPublicProxyHost reports whether a proxy host taken from a public feed may
// be used. It rejects loopback, private, link-local, multicast and other
// special-purpose addresses as well as single-label and internal hostnames,
// so a hostile or broken feed cannot point the worker at cloud metadata or
// Compose-internal services. DNS is not resolved.
func IsPublicProxyHost(host string) bool {
	host = strings.TrimSpace(host)
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	if host == "" {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if addr.Zone() != "" ||
			addr.IsUnspecified() ||
			addr.IsLoopback() ||
			addr.IsPrivate() ||
			addr.IsLinkLocalUnicast() ||
			addr.IsLinkLocalMulticast() ||
			addr.IsInterfaceLocalMulticast() ||
			addr.IsMulticast() {
			return false
		}
		for _, prefix := range nonPublicPrefixes {
			if prefix.Contains(addr) {
				return false
			}
		}
		return true
	}

	name := strings.TrimSuffix(strings.ToLower(host), ".")
	if name == "" || name == "localhost" || !strings.Contains(name, ".") {
		return false
	}
	for _, suffix := range nonPublicHostSuffixes {
		if strings.HasSuffix(name, suffix) {
			return false
		}
	}
	return true
}
