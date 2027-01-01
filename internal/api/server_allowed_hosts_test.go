package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	gen "kingdom/internal/apigen"
)

func TestAllowedHostsEndpoints(t *testing.T) {
	handler, _ := newAPIServerForTestWithConfig(t, ServerConfig{})
	request := func(method, path, key string, body map[string]any, status int) []byte {
		t.Helper()
		response := performJSONRequest(t, handler, requestSpec{method: method, path: "/api/v1" + path, idempotencyKey: key, body: body})
		if response.Code != status {
			t.Fatalf("%s %s: status=%d body=%s", method, path, response.Code, response.Body.String())
		}
		return response.Body.Bytes()
	}

	var added gen.AllowedHost
	if err := json.Unmarshal(request(http.MethodPost, "/network/allowed-hosts", "add-local", map[string]any{"host": "http://127.0.0.1:3000/app"}, http.StatusCreated), &added); err != nil {
		t.Fatal(err)
	}
	if added.Host != "localhost:3000" || !added.Local {
		t.Fatalf("a pasted loopback address is stored as its local entry: %+v", added)
	}
	request(http.MethodPost, "/network/allowed-hosts", "add-public", map[string]any{"host": "Docs.Example.com"}, http.StatusCreated)
	request(http.MethodPost, "/network/allowed-hosts", "add-again", map[string]any{"host": "docs.example.com"}, http.StatusOK)

	body := request(http.MethodPost, "/network/allowed-hosts", "add-wildcard", map[string]any{"host": "*.example.com"}, http.StatusBadRequest)
	if !strings.Contains(string(body), "Wildcards aren't supported") {
		t.Fatalf("a refused entry says why: %s", body)
	}

	var list gen.AllowedHostList
	if err := json.Unmarshal(request(http.MethodGet, "/network/allowed-hosts", "", nil, http.StatusOK), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Hosts) != 2 || list.Hosts[0].Host != "docs.example.com" || list.Hosts[0].Local || list.Hosts[1].Host != "localhost:3000" {
		t.Fatalf("GET lists the canonical entries alphabetically: %+v", list.Hosts)
	}

	request(http.MethodDelete, "/network/allowed-hosts/"+url.PathEscape("localhost:3000"), "remove-local", nil, http.StatusNoContent)
	request(http.MethodDelete, "/network/allowed-hosts/"+url.PathEscape("localhost:3000"), "remove-again", nil, http.StatusNotFound)
}
