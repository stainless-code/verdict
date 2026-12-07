package egress

import (
	"errors"
	"net"
	"net/netip"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
)

// TestOperatorNoProxy pins which destinations skip the operator's proxy.
func TestOperatorNoProxy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		noProxy, host, port string
		want                bool
	}{
		{noProxy: "*", host: "a.test", port: "443", want: true},
		{noProxy: "a.test", host: "a.test", port: "443", want: true},
		{noProxy: "x.test, A.TEST", host: "a.test", port: "443", want: true},
		{noProxy: ".corp.test", host: "api.corp.test", port: "443", want: true},
		{noProxy: "*.corp.test", host: "api.corp.test", port: "443", want: true},
		{noProxy: "corp.test", host: "notcorp.test", port: "443"},
		{noProxy: "a.test:8443", host: "a.test", port: "443"},
		{noProxy: "a.test:443", host: "a.test", port: "443", want: true},
		{noProxy: "10.0.0.0/8", host: "10.1.2.3", port: "443", want: true},
		{noProxy: "10.0.0.0/8", host: "a.test", port: "443"},
		{noProxy: "", host: "a.test", port: "443"},
		{noProxy: "[fd00::1]", host: "fd00::1", port: "443", want: true},
		{noProxy: "[fd00::1]:443", host: "fd00::1", port: "443", want: true},
		{noProxy: "FD00:0:0::1", host: "fd00::1", port: "443", want: true},
		{noProxy: "a.test.", host: "a.test", port: "443", want: true},
	} {
		up, err := operatorProxy([]string{"HTTPS_PROXY=http://proxy.test:3128", "NO_PROXY=" + tc.noProxy})
		if err != nil {
			t.Fatal(err)
		}
		if got := up.bypasses(tc.host, tc.port); got != tc.want {
			t.Errorf("NO_PROXY=%q, %s:%s bypasses = %v, want %v", tc.noProxy, tc.host, tc.port, got, tc.want)
		}
	}
}

// TestOperatorProxyAddress: their proxy may be on loopback, which they named,
// and nowhere else a listed host could not be.
func TestOperatorProxyAddress(t *testing.T) {
	t.Parallel()
	for value, refused := range map[string]bool{
		"127.0.0.1:3128": false, "[::1]:3128": false, "10.0.0.1:3128": false,
		"0.0.0.0:3128": true, "169.254.169.254:80": true, "http://[fe80::1]:3128": true,
	} {
		err := CheckEnv([]string{"HTTPS_PROXY=" + value})
		if (err != nil) != refused {
			t.Errorf("CheckEnv(%q) = %v, want refused %v", value, err, refused)
		}
	}
}

// TestDialControl: the dialer's own hook, which sees each resolved address.
func TestDialControl(t *testing.T) {
	t.Parallel()
	check := control(agentcatalog.HostLocal)
	for address, refused := range map[string]bool{
		"93.184.216.34:443": false, "10.0.0.1:443": false, "[2001:db8::1]:443": false,
		"[64:ff9b::808:808]:443": false, "127.0.0.1:443": true, "[::1]:443": true, "[::]:443": true,
		"[::ffff:169.254.169.254]:80": true, "[fe80::1%1]:443": true, "not an address": true,
	} {
		if err := check("tcp", address, nil); (err != nil) != refused {
			t.Errorf("control(%q) = %v, want refused %v", address, err, refused)
		}
	}
}

// globalAddresses are this machine's, loopback and link-local aside.
func globalAddresses(t *testing.T) []netip.Addr {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	var out []netip.Addr
	for _, addr := range addrs {
		if prefix, err := netip.ParsePrefix(addr.String()); err == nil && prefix.Addr().IsGlobalUnicast() {
			out = append(out, prefix.Addr())
		}
	}
	return out
}

// TestOffLimits: an entry that spells one of this machine's addresses is the
// operator's choice, and a name that leads there is not.
func TestOffLimits(t *testing.T) {
	t.Parallel()
	for _, own := range globalAddresses(t) {
		if offLimits(own.String(), net.InterfaceAddrs)(own) || !offLimits("llm.test", net.InterfaceAddrs)(own) {
			t.Error("this machine's own address is not held to names alone")
		}
	}
}

// TestOwnAddressReadsThroughNAT64: a translator hands the wrapped address back
// to the interface that holds it.
func TestOwnAddressReadsThroughNAT64(t *testing.T) {
	t.Parallel()
	own := []net.Addr{&net.IPNet{IP: net.ParseIP("203.0.113.7")}}
	for address, held := range map[string]bool{
		"203.0.113.7": true, "::ffff:203.0.113.7": true, "64:ff9b::cb00:7107": true,
		"64:ff9b::cb00:7108": false, "2001:db8::cb00:7107": false,
	} {
		if got := isOneOf(own, netip.MustParseAddr(address)); got != held {
			t.Errorf("isOneOf(%s) = %v, want %v", address, got, held)
		}
	}
}

// TestOffLimitsAsksForTheAddressesAsItDials: one this machine gains while a
// name is looked up still counts, and not knowing them refuses.
func TestOffLimitsAsksForTheAddressesAsItDials(t *testing.T) {
	t.Parallel()
	gained := netip.MustParseAddr("203.0.113.9")
	var held []net.Addr
	var failure error
	refused := offLimits("llm.test", func() ([]net.Addr, error) { return held, failure })
	if refused(gained) {
		t.Fatal("refused before this machine held it")
	}
	held = []net.Addr{&net.IPNet{IP: net.ParseIP("203.0.113.9")}}
	if !refused(gained) {
		t.Error("an address gained after the lookup started was reached")
	}
	held, failure = nil, errors.New("no netlink")
	if !refused(gained) {
		t.Error("reached an address without knowing the machine's own")
	}
}

// TestOffLimitsSharedSpace: a name may not lead there; spelling the address is
// the operator's choice, and the metadata service inside it stays closed.
func TestOffLimitsSharedSpace(t *testing.T) {
	t.Parallel()
	none := func() ([]net.Addr, error) { return nil, nil }
	for address, want := range map[string]struct{ byName, spelled bool }{
		"100.63.255.255": {}, "100.128.0.0": {},
		"100.64.0.0": {byName: true}, "100.127.255.255": {byName: true}, "::ffff:100.64.0.1": {byName: true},
		"100.100.100.200": {byName: true, spelled: true},
	} {
		addr := netip.MustParseAddr(address)
		got := offLimits("llm.test", none)(addr)
		if spelled := offLimits(address, none)(addr); got != want.byName || spelled != want.spelled {
			t.Errorf("%s: by name %v, spelled %v; want %+v", address, got, spelled, want)
		}
	}
}
