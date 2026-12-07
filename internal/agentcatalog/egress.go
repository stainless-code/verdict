package agentcatalog

import (
	"net"
	"strconv"
	"strings"
)

// MaxEgressHosts caps one operator list of egress hosts.
const MaxEgressHosts = 64

const (
	maxDNSName  = 253
	maxDNSLabel = 63
	maxPort     = 65535
	httpsPort   = "443"
	notAHost    = "is not a host or host:port"
)

// EgressHost reads one egress entry, `host` or `host:port`, into the
// `host:port` the review proxy matches exactly, or says why it is not one. No
// wildcard, scheme, or path: each entry opens one destination.
func EgressHost(entry string) (address, why string) {
	host, port, why := splitEgressEntry(entry)
	if why != "" {
		return "", why
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	ip := net.ParseIP(host)
	switch {
	case host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		ip != nil && (ip.IsLoopback() || ip.IsUnspecified()):
		return "", "names the host's own loopback: list its port under sandbox.loopback_ports instead"
	case ip == nil && !dnsName(host):
		return "", notAHost
	}
	return net.JoinHostPort(host, port), ""
}

// splitEgressEntry separates an entry's host and port, 443 when it names none.
func splitEgressEntry(entry string) (host, port, why string) {
	host, port, err := net.SplitHostPort(entry)
	if err != nil {
		// Without a port: a name, or an IPv6 address bare or bracketed.
		host, port = strings.TrimSuffix(strings.TrimPrefix(entry, "["), "]"), httpsPort
		if strings.Contains(host, ":") && net.ParseIP(host) == nil {
			return "", "", notAHost
		}
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > maxPort || strconv.Itoa(n) != port {
		return "", "", "needs a port from 1 to 65535"
	}
	return host, port, ""
}

// dnsName also requires a letter in the last label, so a resolver's numeric
// shorthand for an address (`127.1`) is not read as a name.
func dnsName(host string) bool {
	if host == "" || len(host) > maxDNSName {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if label == "" || len(label) > maxDNSLabel ||
			strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" ||
			strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
	}
	last := labels[len(labels)-1]
	return strings.ContainsFunc(last, func(r rune) bool { return r >= 'a' && r <= 'z' }) &&
		!strings.HasPrefix(last, "0x")
}
