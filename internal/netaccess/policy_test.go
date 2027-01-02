package netaccess

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
)

func hosts(t *testing.T, entries ...string) []Host {
	t.Helper()
	var out []Host
	for _, entry := range entries {
		host, err := ParseHost(entry)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, host)
	}
	return out
}

func TestDecideFollowsTheLevelAndAllowedHosts(t *testing.T) {
	allowed := hosts(t, "docs.example.com", "wiki.internal", "localhost:3000", "api.example.com:8443")
	for _, tc := range []struct {
		level Level
		host  string
		port  int
		want  bool
	}{
		{Off, "registry.npmjs.org", 443, false},
		{Off, "docs.example.com", 443, false},
		{Off, "localhost", 3000, false},
		{Limited, "registry.npmjs.org", 443, true},
		{Limited, "docs.example.com", 443, true},
		{Limited, "docs.example.com", 80, true},
		{Limited, "api.example.com", 8443, true},
		{Limited, "api.example.com", 443, false},
		{Limited, "example.org", 443, false},
		{Limited, "localhost", 3000, true},
		{Limited, "127.0.0.1", 3000, true},
		{Limited, "localhost", 3001, false},
		{Full, "example.org", 443, true},
		{Full, "example.org", 8080, true},
		{Full, "93.184.216.34", 443, true},
		{Full, "wiki.internal", 80, true},
		{Full, "localhost", 3001, false},
	} {
		policy := Policy{Level: tc.level, Allowed: allowed}
		if got := policy.Decide(tc.host, tc.port); got.Allowed != tc.want {
			t.Errorf("%s: Decide(%s, %d) = %+v, want allowed=%v", tc.level, tc.host, tc.port, got, tc.want)
		}
	}
}

func TestDecideNeverAllowsKingdomsOwnPorts(t *testing.T) {
	policy := Policy{Level: Full, Allowed: hosts(t, "localhost:47991"), KingdomPorts: []int{47991}}
	if got := policy.Decide("localhost", 47991); got.Allowed || !strings.Contains(got.Reason, "Kingdom") {
		t.Fatalf("Kingdom's API port was allowed: %+v", got)
	}
	if ports := policy.LoopbackPorts(); len(ports) != 0 {
		t.Fatalf("Kingdom's API port became a local port for commands: %v", ports)
	}
}

func TestLoopbackPortsAreTheAllowedLocalApps(t *testing.T) {
	allowed := hosts(t, "localhost:3000", "localhost:5432", "wiki.internal")
	if got := (Policy{Level: Limited, Allowed: allowed}).LoopbackPorts(); len(got) != 2 || got[0] != 3000 || got[1] != 5432 {
		t.Fatalf("LoopbackPorts = %v", got)
	}
	if got := (Policy{Level: Off, Allowed: allowed}).LoopbackPorts(); len(got) != 0 {
		t.Fatalf("Off opens no local ports: %v", got)
	}
}

func TestHostMatches(t *testing.T) {
	anyPort, onePort, local := hosts(t, "example.com")[0], hosts(t, "example.com:8443")[0], hosts(t, "localhost:3000")[0]
	if !anyPort.Matches("example.com", 443) || !anyPort.Matches("EXAMPLE.com.", 80) {
		t.Error("an entry without a port allows every port of its host")
	}
	if anyPort.Matches("api.example.com", 443) {
		t.Error("an entry names one host, not its subdomains")
	}
	if !onePort.Matches("example.com", 8443) || onePort.Matches("example.com", 443) {
		t.Error("an entry with a port allows only that port")
	}
	for _, host := range []string{"localhost", "127.0.0.1", "::1", "[::1]"} {
		if !local.Matches(host, 3000) {
			t.Errorf("a local app's entry doesn't match %s", host)
		}
	}
}

func fakeDialer(answers map[string][]string, interfaces ...string) Dialer {
	return Dialer{
		Lookup: func(_ context.Context, host string) ([]netip.Addr, error) {
			var out []netip.Addr
			for _, value := range answers[host] {
				out = append(out, netip.MustParseAddr(value))
			}
			if len(out) == 0 {
				return nil, errors.New("no such host")
			}
			return out, nil
		},
		InterfaceAddrs: func() ([]net.Addr, error) {
			out := []net.Addr{&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)}}
			for _, value := range interfaces {
				out = append(out, &net.IPNet{IP: net.ParseIP(value), Mask: net.CIDRMask(24, 32)})
			}
			return out, nil
		},
	}
}

func TestResolveChecksEveryAddress(t *testing.T) {
	dialer := fakeDialer(map[string][]string{
		"example.org":      {"93.184.216.34"},
		"rebind.example":   {"93.184.216.34", "10.0.0.8"},
		"wiki.internal":    {"10.0.0.5"},
		"mapped.example":   {"::ffff:192.168.1.4"},
		"metadata.example": {"169.254.169.254"},
		"imds6.example":    {"fd00:ec2::254"},
		"nat64.example":    {"64:ff9b::5db8:d822"},
		"nat64-private":    {"64:ff9b::a00:5"},
		"tailnet.example":  {"100.101.102.103"},
		"self.example":     {"192.168.1.50"},
		"dev.test":         {"127.0.0.1"},
		"portless.example": {"127.0.0.1"},
	}, "192.168.1.50")
	policy := Policy{Level: Full, Allowed: hosts(t, "wiki.internal", "tailnet.example", "dev.test:5173", "imds6.example", "portless.example"), KingdomPorts: []int{47991}}
	for _, tc := range []struct {
		host   string
		port   int
		reason string
	}{
		{"example.org", 443, ""},
		{"rebind.example", 443, "private address"},
		{"wiki.internal", 80, ""},
		{"mapped.example", 443, "private address"},
		{"metadata.example", 80, "link-local"},
		{"imds6.example", 80, "metadata"},
		{"nat64.example", 443, ""},
		{"nat64-private", 443, "private address"},
		{"tailnet.example", 443, ""},
		{"self.example", 80, "this machine"},
		{"dev.test", 5173, ""},
		{"portless.example", 22, "this machine"},
		{"localhost", 47991, "Kingdom"},
		{"127.0.0.1", 22, "this machine"},
		{"10.0.0.9", 80, "private address"},
		{"missing.example", 443, "no address was found"},
	} {
		_, _, err := dialer.Resolve(context.Background(), policy, tc.host, tc.port)
		switch {
		case tc.reason == "" && err != nil:
			t.Errorf("Resolve(%s:%d): %v", tc.host, tc.port, err)
		case tc.reason != "" && (err == nil || !strings.Contains(err.Error(), tc.reason)):
			t.Errorf("Resolve(%s:%d) = %v, want a refusal naming %q", tc.host, tc.port, err, tc.reason)
		}
	}
}

func TestLocalhostIsTriedOnBothLoopbackAddresses(t *testing.T) {
	policy := Policy{Level: Limited, Allowed: hosts(t, "localhost:3000")}
	_, addresses, err := fakeDialer(nil).Resolve(context.Background(), policy, "localhost", 3000)
	if err != nil || len(addresses) != 2 || addresses[0].String() != "127.0.0.1" || addresses[1].String() != "::1" {
		t.Fatalf("addresses = %v, %v", addresses, err)
	}
}

func TestRefusalNamesTheHostAndReason(t *testing.T) {
	_, _, err := fakeDialer(nil).Resolve(context.Background(), Policy{Level: Limited}, "example.org", 443)
	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Host != "example.org" || refusal.Port != 443 {
		t.Fatalf("Resolve returned %v, want a Refusal", err)
	}
	if got := err.Error(); got != "Kingdom refused example.org:443: it isn't in Allowed Hosts, and this run's Internet Access is Limited" {
		t.Fatalf("refusal text = %q", got)
	}
}
