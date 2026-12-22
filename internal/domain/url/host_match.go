package url

import (
	"net"
	"net/url"
	"strings"
)

// URIHostMatchesAny reports whether rawURI has a host equal to one of hosts or
// below it in the DNS hierarchy. Host comparison ignores case and a trailing
// dot. Unparsable URIs and URIs without a host match nothing. IP addresses
// match only exactly, never as parent domains.
func URIHostMatchesAny(rawURI string, hosts []string) bool {
	parsed, err := url.Parse(rawURI)
	if err != nil {
		return false
	}
	host := normalizeMatchHost(parsed.Hostname())
	if host == "" {
		return false
	}

	ip := isIPLiteral(host)
	for _, candidate := range hosts {
		candidate = normalizeMatchHost(candidate)
		if candidate == "" {
			continue
		}
		if host == candidate {
			return true
		}
		if !ip && !isIPLiteral(candidate) && strings.HasSuffix(host, "."+candidate) {
			return true
		}
	}
	return false
}

func normalizeMatchHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

func isIPLiteral(host string) bool {
	address, _, _ := strings.Cut(host, "%")
	return net.ParseIP(address) != nil
}
