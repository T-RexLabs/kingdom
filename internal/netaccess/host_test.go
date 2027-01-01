package netaccess

import "testing"

func TestParseHostCanonicalizesEntries(t *testing.T) {
	for _, tc := range []struct {
		entry, want string
		local       bool
	}{
		{"example.com", "example.com", false},
		{"  API.Example.COM.  ", "api.example.com", false},
		{"https://docs.example.com/guide?x=1", "docs.example.com", false},
		{"example.com:8443", "example.com:8443", false},
		{"localhost:3000", "localhost:3000", true},
		{"http://127.0.0.1:5432", "localhost:5432", true},
		{"[::1]:6379", "localhost:6379", true},
		{"wiki", "wiki", true},
		{"wiki.internal", "wiki.internal", true},
		{"printer.local", "printer.local", true},
		{"nas.home.arpa:8080", "nas.home.arpa:8080", true},
		{"10.0.0.5", "10.0.0.5", true},
		{"192.168.1.20:8080", "192.168.1.20:8080", true},
		{"[fd00::5]:80", "[fd00::5]:80", true},
		{"93.184.216.34", "93.184.216.34", false},
		{"127.0.0.1.:8080", "localhost:8080", true},
		{"100.100.1.1", "100.100.1.1", true},
		{"example.com:080", "example.com:80", false},
	} {
		host, err := ParseHost(tc.entry)
		if err != nil {
			t.Errorf("ParseHost(%q): %v", tc.entry, err)
			continue
		}
		if host.String() != tc.want || host.Local() != tc.local {
			t.Errorf("ParseHost(%q) = %q local=%v, want %q local=%v", tc.entry, host.String(), host.Local(), tc.want, tc.local)
		}
	}
}

func TestParseHostRefusesWhatItCannotEnforce(t *testing.T) {
	for _, entry := range []string{
		"", "localhost", "127.0.0.1", "*.example.com", "exa mple.com", "-bad.com", "bad-.com",
		"example.com:0", "example.com:70000", "example.com:http", "ftp://example.com", "bücher.de",
		"user@example.com", "0.0.0.0:80", "[::]:80", "169.254.169.254", "metadata.google.internal",
		"169.254.169.254.", "0.0.0.0.", "127.1", "2130706433", "0x7f000001", "10.0.0.0x1",
		"fd00::1%en0", "[fd00::1%en0]:80", "fd00:ec2::254", "100.100.100.200", "224.0.0.1",
		"255.255.255.255", "example.com:+80", "localhost:80", "127.0.0.1:443",
	} {
		if host, err := ParseHost(entry); err == nil {
			t.Errorf("ParseHost(%q) = %q, want an error", entry, host.String())
		}
	}
}
