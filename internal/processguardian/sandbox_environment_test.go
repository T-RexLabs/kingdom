package processguardian

import (
	"slices"
	"testing"
)

func TestProxyEnvironmentCoversEveryClientsVariables(t *testing.T) {
	got := proxyEnvironment("http://kingdom:secret@127.0.0.1:42371")
	want := []string{
		"HTTP_PROXY=http://kingdom:secret@127.0.0.1:42371", "HTTPS_PROXY=http://kingdom:secret@127.0.0.1:42371",
		"http_proxy=http://kingdom:secret@127.0.0.1:42371", "https_proxy=http://kingdom:secret@127.0.0.1:42371",
		"NO_PROXY=localhost,127.0.0.1,::1", "no_proxy=localhost,127.0.0.1,::1",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("proxyEnvironment = %q", got)
	}
	if !SandboxSetsVariable("no_proxy") {
		t.Fatal("a command could set its own NO_PROXY")
	}
}
