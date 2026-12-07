package agentcatalog

import (
	"net"
	"net/netip"
	"slices"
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

var (
	thisNetwork = netip.PrefixFrom(netip.IPv4Unspecified(), 8)
	// RFC 6052: a translator hands the address embedded under the well-known
	// prefix back to IPv4, and under the local one the layout is the
	// network's own, so nothing there can be read.
	nat64      = netip.MustParsePrefix("64:ff9b::/96")
	nat64Local = netip.MustParsePrefix("64:ff9b:1::/48")
	// Cloud metadata services that answer outside link-local.
	metadata = []netip.Addr{
		netip.AddrFrom4([net.IPv4len]byte{100, 100, 100, 200}),
		netip.MustParseAddr("fd00:ec2::254"), netip.MustParseAddr("fd20:ce::254"),
	}
)

// Unwrapped is the address a connection to addr arrives at: an IPv4 address
// carried inside IPv6, mapped or translated, is that address.
func Unwrapped(addr netip.Addr) netip.Addr {
	addr = addr.WithZone("").Unmap()
	if !nat64.Contains(addr) {
		return addr
	}
	wrapped := addr.As16()
	return netip.AddrFrom4([net.IPv4len]byte(wrapped[net.IPv6len-net.IPv4len:]))
}

// HostLocal reports an address that is this machine, its link (where most
// clouds serve metadata), or a metadata service outside it: nowhere an egress
// host may lead, whatever name or IPv6 wrapping led there.
func HostLocal(addr netip.Addr) bool {
	addr = Unwrapped(addr)
	return addr.IsLoopback() || addr.IsUnspecified() || addr.IsLinkLocalUnicast() || addr.IsMulticast() ||
		thisNetwork.Contains(addr) || nat64Local.Contains(addr) || slices.Contains(metadata, addr)
}

// LoopbackName reports a name that hosts files and resolvers give this
// machine.
func LoopbackName(host string) bool {
	switch host {
	case "localhost", "localhost.localdomain", "localhost4", "localhost4.localdomain4",
		"localhost6", "localhost6.localdomain6", "ip6-localhost", "ip6-loopback":
		return true
	default:
		return strings.HasSuffix(host, ".localhost")
	}
}

// CanonicalHost is the one spelling a destination is matched by.
func CanonicalHost(host string) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return host
}

// EgressHost reads one egress entry, `host` or `host:port`, into the
// `host:port` the review proxy matches exactly, or says why it is not one. No
// wildcard, scheme, or path: each entry opens one destination.
func EgressHost(entry string) (address, why string) {
	host, port, why := splitEgressEntry(entry)
	if why != "" {
		return "", why
	}
	host = CanonicalHost(host)
	if why := unreachable(host); why != "" {
		return "", why
	}
	return net.JoinHostPort(host, port), ""
}

// unreachable says why the proxy would never connect to host, or "".
func unreachable(host string) string {
	const ownLoopback = "names the host's own loopback: list its port under sandbox.loopback_ports instead"
	addr, err := netip.ParseAddr(host)
	switch {
	case LoopbackName(host):
		return ownLoopback
	case err != nil && dnsName(host):
		return ""
	case err != nil || addr.Zone() != "":
		return notAHost
	case addr.IsUnspecified():
		return "is an unspecified address, not a destination: name localhost and list its port under " +
			"sandbox.loopback_ports for a service on this machine"
	case addr.IsLoopback():
		return ownLoopback
	case HostLocal(addr):
		return "is a link-local, multicast, or cloud metadata address, which the review proxy never connects to"
	default:
		return ""
	}
}

// splitEgressEntry separates an entry's host and port, 443 when it names none.
func splitEgressEntry(entry string) (host, port, why string) {
	host, port, err := net.SplitHostPort(entry)
	if err != nil {
		// Without a port: a name, or an IPv6 address bare or bracketed.
		host, port = unbracket(entry), httpsPort
	}
	if !spelledAsIPv6(entry, host) {
		return "", "", notAHost
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > maxPort || strconv.Itoa(n) != port {
		return "", "", "needs a port from 1 to 65535"
	}
	return host, port, ""
}

// spelledAsIPv6 holds brackets and colons to an IPv6 address.
func spelledAsIPv6(entry, host string) bool {
	if !strings.HasPrefix(entry, "[") && !strings.Contains(host, ":") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Is6()
}

// unbracket drops a matched pair of brackets.
func unbracket(entry string) string {
	inner, opened := strings.CutPrefix(entry, "[")
	if inner, closed := strings.CutSuffix(inner, "]"); opened && closed {
		return inner
	}
	return entry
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
	return strings.ContainsFunc(last, func(r rune) bool { return r >= 'a' && r <= 'z' }) && !hexNumber(last)
}

// hexNumber reports a label a resolver reads as part of an address.
func hexNumber(label string) bool {
	digits, prefixed := strings.CutPrefix(label, "0x")
	return prefixed && strings.Trim(digits, "0123456789abcdef") == ""
}
