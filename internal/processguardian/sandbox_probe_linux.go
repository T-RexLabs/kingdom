package processguardian

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

const linuxSandboxRelayProbe = "probe-relay"

func probeSandboxProxy(ctx context.Context, executable string) error {
	root, err := os.MkdirTemp("/tmp", "kingdom-bubblewrap-proxy-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	workspace, scratch, home := filepath.Join(root, "workspace"), filepath.Join(root, "scratch"), filepath.Join(root, "home")
	for _, directory := range []string{workspace, scratch, home} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			return err
		}
	}
	token, err := newRandomHex(16)
	if err != nil {
		return err
	}
	socket := filepath.Join(root, "proxy")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	secret := "Basic " + base64.StdEncoding.EncodeToString([]byte("probe:"+token))
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodConnect || req.Host != "fixture.invalid:443" || req.Header.Get("Proxy-Authorization") != secret {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	// The negative control lives in the host network namespace. No DNS or
	// external fixture is needed for either half of the check.
	canary, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer canary.Close()
	proxyPeer := "127.0.0.1:39111"
	if canary.Addr().String() == proxyPeer {
		proxyPeer = "127.0.0.1:39112"
	}
	proxy := (&url.URL{Scheme: "http", Host: proxyPeer, User: url.UserPassword("probe", token)}).String()
	command := Command{
		Path: linuxSandboxInit, Args: []string{HiddenSandboxMode, linuxSandboxRelayProbe, canary.Addr().String()}, Dir: workspace,
		Sandbox: &SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: home, ProxyURL: proxy, ProxySocket: socket},
	}
	if err := runLinuxSandboxProbe(ctx, executable, command); err != nil {
		return fmt.Errorf("Linux sandbox proxy relay probe: %w", err)
	}
	return nil
}

func checkLinuxSandboxProxy(unrelated string) error {
	proxy, err := url.Parse(os.Getenv("HTTPS_PROXY"))
	if err != nil || proxy.User == nil {
		return fmt.Errorf("probe HTTPS proxy URL is missing or invalid")
	}
	password, _ := proxy.User.Password()
	secret := "Basic " + base64.StdEncoding.EncodeToString([]byte(proxy.User.Username()+":"+password))
	proxyConnection, err := net.DialTimeout("tcp4", proxy.Host, time.Second)
	if err != nil {
		return fmt.Errorf("connect to the namespace relay: %w", err)
	}
	defer proxyConnection.Close()
	if err := proxyConnection.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(proxyConnection, "CONNECT fixture.invalid:443 HTTP/1.1\r\nHost: fixture.invalid:443\r\nProxy-Authorization: %s\r\n\r\n", secret); err != nil {
		return err
	}
	response, err := http.ReadResponse(bufio.NewReader(proxyConnection), &http.Request{Method: http.MethodConnect})
	if err != nil {
		return fmt.Errorf("read the namespace relay response: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		return fmt.Errorf("the namespace relay did not reach the authenticated fixture: HTTP %d", response.StatusCode)
	}
	if connection, err := net.DialTimeout("tcp4", unrelated, 500*time.Millisecond); err == nil {
		_ = connection.Close()
		return fmt.Errorf("namespace reached the unrelated host loopback listener")
	}
	return nil
}
