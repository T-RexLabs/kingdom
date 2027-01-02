package browserruntime

import (
	"slices"
	"testing"
)

// A tab lists the hosts its pages asked for since the last call: the page's
// own and what it loaded, each once.
func TestTabListsTheHostsItsPagesAskedFor(t *testing.T) {
	launcher := testLauncher(t)
	asset := site(t, htmlHandler(`body{}`))
	page := site(t, htmlHandler(`<!doctype html><html><head><link rel="stylesheet" href="`+asset.url("/style.css")+`"><link rel="stylesheet" href="`+asset.url("/more.css")+`"></head><body>Hi</body></html>`))
	tab := newTab(t, launch(t, launcher, page, asset))
	if err := tab.Navigate(t.Context(), page.url("/")); err != nil {
		t.Fatal(err)
	}
	if err := tab.Settle(t.Context()); err != nil {
		t.Fatal(err)
	}
	hosts := tab.RequestedHosts()
	slices.Sort(hosts)
	want := []string{asset.host(), page.host()}
	slices.Sort(want)
	if !slices.Equal(hosts, want) {
		t.Fatalf("requested hosts = %v, want %v", hosts, want)
	}
	if again := tab.RequestedHosts(); len(again) != 0 {
		t.Fatalf("hosts are listed once: %v", again)
	}
}
