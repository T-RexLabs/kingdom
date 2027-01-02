package prompts

import (
	"fmt"
	"strings"
	"testing"
)

// The access line says what the agent can reach, in words for its own tools,
// and names the Allowed Hosts where they matter.
func TestInternetAccessSaysWhatTheAgentCanReach(t *testing.T) {
	for _, tc := range []struct {
		name   string
		access InternetAccess
		want   []string
		not    []string
	}{
		{"full with a shell", InternetAccess{Level: "full", Browser: true, Commands: true},
			[]string{"Internet Access is Full.", "You can search the web", "open any public web page", "your commands reach any public host", "This machine and private networks are reached only through Allowed Hosts, and there are none.", "may only show as a failed connection"}, nil},
		{"full lists private hosts", InternetAccess{Level: "full", Browser: true, AllowedHosts: []string{"localhost:5432", "wiki.internal"}},
			[]string{"only through Allowed Hosts: localhost:5432, wiki.internal."}, []string{"commands"}},
		{"limited", InternetAccess{Level: "limited", Browser: true, Commands: true, AllowedHosts: []string{"docs.example.com"}},
			[]string{"Internet Access is Limited.", "You can search the web", "your browser and commands reach only the package registries and the Allowed Hosts: docs.example.com."}, nil},
		{"limited without hosts", InternetAccess{Level: "limited", Browser: true},
			[]string{"your browser reaches only the package registries; there are no Allowed Hosts."}, []string{"commands"}},
		{"off", InternetAccess{Level: "off", Browser: true, Commands: true},
			[]string{"Internet Access is Off.", "You can't search the web", "your browser and commands reach nothing outside Kingdom"}, []string{"Allowed Hosts"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := tc.access.text()
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("missing %q in:\n%s", want, text)
				}
			}
			for _, not := range tc.not {
				if strings.Contains(text, not) {
					t.Errorf("unexpected %q in:\n%s", not, text)
				}
			}
			if !strings.Contains(text, "Don't try to reach a refused host another way") {
				t.Errorf("no word on refusals in:\n%s", text)
			}
		})
	}
	if (InternetAccess{}).text() != "" {
		t.Fatal("an unknown level says something")
	}
	if text := (InternetAccess{Level: "limited"}).text(); text != "Internet Access is Limited. You can search the web." {
		t.Fatalf("an agent that reaches nothing itself: %q", text)
	}
	many := make([]string, 25)
	for i := range many {
		many[i] = fmt.Sprintf("h%02d.example", i)
	}
	if text := (InternetAccess{Level: "limited", Browser: true, AllowedHosts: many}).text(); !strings.Contains(text, "h19.example and 5 more.") || strings.Contains(text, "h20.example") {
		t.Fatalf("a long list of hosts: %q", text)
	}
}
