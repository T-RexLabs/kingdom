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
	} {
		if host, err := ParseHost(entry); err == nil {
			t.Errorf("ParseHost(%q) = %q, want an error", entry, host.String())
		}
	}
}

func TestHostMatches(t *testing.T) {
	anyPort, _ := ParseHost("example.com")
	onePort, _ := ParseHost("example.com:8443")
	if !anyPort.Matches("example.com", 443) || !anyPort.Matches("EXAMPLE.com.", 80) {
		t.Error("an entry without a port allows every port of its host")
	}
	if anyPort.Matches("api.example.com", 443) {
		t.Error("an entry names one host, not its subdomains")
	}
	if !onePort.Matches("example.com", 8443) || onePort.Matches("example.com", 443) {
		t.Error("an entry with a port allows only that port")
	}
}
