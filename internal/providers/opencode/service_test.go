package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/processguardian"
	"kingdom/internal/testutil/testdb"
)

type serviceRunnerFunc func(context.Context, processguardian.Command, processguardian.PersistOwnership) (processguardian.Handle, error)

func (f serviceRunnerFunc) Start(ctx context.Context, command processguardian.Command, persist processguardian.PersistOwnership) (processguardian.Handle, error) {
	return f(ctx, command, persist)
}

type serviceTestHandle struct {
	stdout *io.PipeReader
	writer *io.PipeWriter
	input  serviceTestInput
	done   chan struct{}
	once   sync.Once
	result processguardian.Result
}

type serviceTestInput struct{ closed atomic.Bool }

func (s *serviceTestInput) Write(p []byte) (int, error) { return len(p), nil }
func (s *serviceTestInput) Close() error                { s.closed.Store(true); return nil }

func newServiceTestHandle(endpoint string) *serviceTestHandle {
	reader, writer := io.Pipe()
	handle := &serviceTestHandle{stdout: reader, writer: writer, done: make(chan struct{}), result: processguardian.Result{Quiescent: true}}
	go func() {
		_, _ = fmt.Fprintln(writer, endpoint)
	}()
	return handle
}

func (h *serviceTestHandle) GuardID() string       { return "service-test-guard" }
func (h *serviceTestHandle) Stdin() io.WriteCloser { return &h.input }
func (h *serviceTestHandle) Stdout() io.ReadCloser { return h.stdout }
func (h *serviceTestHandle) Stderr() io.ReadCloser { return io.NopCloser(strings.NewReader("")) }
func (h *serviceTestHandle) Cancel(context.Context) error {
	h.once.Do(func() { _ = h.input.Close(); _ = h.writer.Close(); close(h.done) })
	return nil
}
func (h *serviceTestHandle) Wait(ctx context.Context) (processguardian.Result, error) {
	select {
	case <-ctx.Done():
		return processguardian.Result{}, ctx.Err()
	case <-h.done:
		return h.result, nil
	}
}

func serviceFixture(t *testing.T, handler http.HandlerFunc) (*Service, string) {
	t.Helper()
	if handler == nil {
		handler = func(w http.ResponseWriter, r *http.Request) {
			user, password, ok := r.BasicAuth()
			if !ok || user != "opencode" || len(password) != 64 {
				http.Error(w, "authentication required", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/info":
				_, _ = io.WriteString(w, `{"version":"2.0.29","pid":123,"urls":[],"paths":{"tmp":"/tmp"}}`)
			case "/api/config":
				_, _ = io.WriteString(w, `[{"type":"document","info":{"formatter":false}}]`)
			default:
				http.NotFound(w, r)
			}
		}
	}
	server := httptest.NewServer(managedServerRoutes(handler))
	t.Cleanup(server.Close)
	service, err := NewService(ServiceConfig{RunHomesRoot: testRunHomesRoot(t), BinaryPath: "fixture-opencode", WorkDir: t.TempDir(), RuntimeRoot: t.TempDir(), Env: []string{"PATH=" + os.Getenv("PATH")}, Requests: testAuthority(t), Sessions: noSessions{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	return service, `{"url":"` + server.URL + `"}`
}

// managedServerRoutes answers what every managed server provides beside the
// routes a test controls: the loaded Kingdom plugin and a connected event
// stream that stays open until the client leaves.
func managedServerRoutes(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/plugin":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"`+pluginID+`","state":{"status":"active"}}]}`)
		case "/api/event":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"server.connected\"}\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			handler(w, r)
		}
	}
}

func testAuthority(t *testing.T) *providerrequest.Authority {
	t.Helper()
	return providerrequest.NewAuthority(testdb.Open(t), nil)
}

func TestServiceStartsLazilyAndCollapsesConcurrentClients(t *testing.T) {
	t.Parallel()
	service, endpoint := serviceFixture(t, nil)
	var starts atomic.Int32
	var handle *serviceTestHandle
	service.runner = serviceRunnerFunc(func(_ context.Context, command processguardian.Command, persist processguardian.PersistOwnership) (processguardian.Handle, error) {
		starts.Add(1)
		if persist == nil {
			t.Error("service launch must be recorded before the server runs")
		}
		if !reflect.DeepEqual(command.Args, []string{"serve", "--stdio", "--hostname", "127.0.0.1", "--port", "0"}) {
			t.Errorf("unexpected command args: %v", command.Args)
		}
		handle = newServiceTestHandle(endpoint)
		return handle, nil
	})
	if starts.Load() != 0 {
		t.Fatal("construction launched a server")
	}
	const callers = 24
	clients := make(chan *Client, callers)
	errs := make(chan error, callers)
	var wait sync.WaitGroup
	for range callers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			client, err := service.Client(context.Background())
			clients <- client
			errs <- err
		}()
	}
	wait.Wait()
	close(clients)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var first *Client
	for client := range clients {
		if first == nil {
			first = client
		}
		if client != first {
			t.Fatal("concurrent callers received different clients")
		}
	}
	if starts.Load() != 1 || handle.input.closed.Load() {
		t.Fatalf("starts=%d stdin closed=%v", starts.Load(), handle.input.closed.Load())
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if !handle.input.closed.Load() {
		t.Fatal("server input lease remained open")
	}
	if _, err := service.Client(context.Background()); err == nil {
		t.Fatal("closed service resurrected")
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 1 {
		t.Fatalf("closed service started again: %d", starts.Load())
	}
}

func TestServiceCallerCancellationDoesNotCancelSharedStartup(t *testing.T) {
	t.Parallel()
	service, endpoint := serviceFixture(t, nil)
	started, release := make(chan struct{}), make(chan struct{})
	service.runner = serviceRunnerFunc(func(ctx context.Context, _ processguardian.Command, _ processguardian.PersistOwnership) (processguardian.Handle, error) {
		close(started)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return newServiceTestHandle(endpoint), nil
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { _, err := service.Client(ctx); first <- err }()
	<-started
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(release)
	if _, err := service.Client(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestServiceCloseDuringStartupPreventsResurrection(t *testing.T) {
	t.Parallel()
	service, _ := serviceFixture(t, nil)
	started := make(chan struct{})
	var starts atomic.Int32
	service.runner = serviceRunnerFunc(func(ctx context.Context, _ processguardian.Command, _ processguardian.PersistOwnership) (processguardian.Handle, error) {
		starts.Add(1)
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	done := make(chan error, 1)
	go func() { _, err := service.Client(context.Background()); done <- err }()
	<-started
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("startup succeeded after close")
	}
	if _, err := service.Client(context.Background()); err == nil {
		t.Fatal("closed service resurrected")
	}
	if starts.Load() != 1 {
		t.Fatal(starts.Load())
	}
}

func TestServiceFailedStartCanRetryAfterQuiescence(t *testing.T) {
	t.Parallel()
	service, endpoint := serviceFixture(t, nil)
	var starts atomic.Int32
	service.runner = serviceRunnerFunc(func(context.Context, processguardian.Command, processguardian.PersistOwnership) (processguardian.Handle, error) {
		if starts.Add(1) == 1 {
			return nil, errors.New("fixture launch failure")
		}
		return newServiceTestHandle(endpoint), nil
	})
	if _, err := service.Client(context.Background()); err == nil {
		t.Fatal("failed launch succeeded")
	}
	if _, err := service.Client(context.Background()); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 2 {
		t.Fatal(starts.Load())
	}
}

func TestServiceRejectsUnhealthyAndConflictingConfiguration(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"health", "formatter"} {
		t.Run(mode, func(t *testing.T) {
			service, endpoint := serviceFixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/info" {
					if mode == "health" {
						http.Error(w, "unavailable", 503)
						return
					}
					_, _ = io.WriteString(w, `{"version":"2.0.29","pid":123,"urls":[],"paths":{"tmp":"/tmp"}}`)
					return
				}
				_, _ = io.WriteString(w, `[{"type":"document","info":{"formatter":false}},{"type":"document","info":{"formatter":{"prettier":{}}}}]`)
			})
			var handle *serviceTestHandle
			service.runner = serviceRunnerFunc(func(context.Context, processguardian.Command, processguardian.PersistOwnership) (processguardian.Handle, error) {
				handle = newServiceTestHandle(endpoint)
				return handle, nil
			})
			if _, err := service.Client(context.Background()); err == nil {
				t.Fatal("invalid readiness succeeded")
			}
			select {
			case <-handle.done:
			default:
				t.Fatal("failed server not stopped")
			}
		})
	}
}

func TestServiceStartupTimeoutStopsGuardedProcess(t *testing.T) {
	t.Parallel()
	service, _ := serviceFixture(t, nil)
	service.startLimit = 20 * time.Millisecond
	var handle *serviceTestHandle
	service.runner = serviceRunnerFunc(func(context.Context, processguardian.Command, processguardian.PersistOwnership) (processguardian.Handle, error) {
		handle = newServiceTestHandle(`{"url":"http://0.0.0.0:8080"}`)
		return handle, nil
	})
	if _, err := service.Client(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	select {
	case <-handle.done:
	default:
		t.Fatal("timed out process not cancelled")
	}
}

func TestServiceEnvironmentKeepsOnlyTheUsersProviderSettings(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	userConfig := filepath.Join(root, "xdg-config", "opencode")
	explicit := filepath.Join(root, "elsewhere", "explicit.json")
	writeTestFile(t, filepath.Join(userConfig, "opencode.json"), `{
		"provider": {"local": {"options": {"baseURL": "from-json", "apiKey": "{file:keys/local}"}}},
		"mcp": {"browser": {"type": "local", "command": ["browser-mcp"]}},
		"plugin": ["personal-plugin"],
		"instructions": ["personal.md"]
	}`)
	writeTestFile(t, filepath.Join(userConfig, "opencode.jsonc"), `{
		// A later file overrides an earlier one, key by key.
		"provider": {"local": {"options": {"baseURL": "from-jsonc",},},},
		"enabled_providers": ["local", "hosted"],
	}`)
	writeTestFile(t, explicit, `{
		"providers": {"hosted": {"settings": {"apiKey": "{file:/absolute/key}", "token": "{env:HOSTED_TOKEN}"}}},
		"policies": [
			{"action": "provider.use", "resource": "blocked", "effect": "deny"},
			{"action": "tool.use", "resource": "*", "effect": "deny"}
		],
		"agents": {"personal": {}}
	}`)
	inherited := []string{
		"PATH=/fixture/bin", "OPENAI_API_KEY=fixture-key", "XDG_CONFIG_HOME=" + filepath.Join(root, "xdg-config"),
		"OPENCODE_CONFIG=" + explicit, "OPENCODE_CONFIG_PROJECT_DISABLE=0", "OPENCODE_DISABLE_PROJECT_CONFIG=0",
		`OPENCODE_CONFIG_CONTENT={"provider":{"local":{"options":{"headers":{"X-Team":"one"}}}},"plugins":["/user/plugin"],"formatter":{"prettier":{}}}`,
	}
	runtimeRoot := filepath.Join(root, "runtime")
	env, err := serviceEnvironment(inherited, root, runtimeRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, kept := range inherited[:2] {
		if !slices.Contains(env, kept) {
			t.Fatalf("lost inherited entry %s", strings.SplitN(kept, "=", 2)[0])
		}
	}
	want := map[string]string{
		"OPENCODE_CONFIG_DIR":             filepath.Join(runtimeRoot, "config"),
		"OPENCODE_DISABLE_CLAUDE_CODE":    "1",
		"OPENCODE_CONFIG_PROJECT_DISABLE": "1",
		"OPENCODE_DISABLE_PROJECT_CONFIG": "1",
		"OPENCODE_CONFIG":                 "",
	}
	for name, value := range want {
		if got := serviceEnvValue(env, name); got != value {
			t.Fatalf("%s = %q, want %q", name, got, value)
		}
	}
	var config struct {
		Provider struct {
			Local struct {
				Options struct {
					BaseURL string            `json:"baseURL"`
					APIKey  string            `json:"apiKey"`
					Headers map[string]string `json:"headers"`
				} `json:"options"`
			} `json:"local"`
		} `json:"provider"`
		Providers struct {
			Hosted struct {
				Settings map[string]string `json:"settings"`
			} `json:"hosted"`
		} `json:"providers"`
		Policies  []map[string]string `json:"policies"`
		Plugins   []string            `json:"plugins"`
		Formatter json.RawMessage     `json:"formatter"`
		Snapshots json.RawMessage     `json:"snapshots"`
	}
	inline := serviceEnvValue(env, "OPENCODE_CONFIG_CONTENT")
	if err := json.Unmarshal([]byte(inline), &config); err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(inline), &keys); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(keys)); !slices.Equal(got, []string{"formatter", "plugins", "policies", "provider", "providers", "snapshots", "websearch"}) {
		t.Fatalf("inline configuration keys %v", got)
	}
	if string(keys["websearch"]) != `{"provider":"parallel"}` {
		t.Fatalf("search service = %s, want Parallel", keys["websearch"])
	}
	local := config.Provider.Local.Options
	if local.BaseURL != "from-jsonc" || local.APIKey != "{file:"+filepath.Join(userConfig, "keys", "local")+"}" || local.Headers["X-Team"] != "one" {
		t.Fatalf("local provider %+v", local)
	}
	hosted := config.Providers.Hosted.Settings
	if hosted["apiKey"] != "{file:/absolute/key}" || hosted["token"] != "{env:HOSTED_TOKEN}" {
		t.Fatalf("hosted provider %+v", hosted)
	}
	wantPolicies := []map[string]string{
		{"action": "provider.use", "resource": "*", "effect": "deny"},
		{"action": "provider.use", "resource": "local", "effect": "allow"},
		{"action": "provider.use", "resource": "hosted", "effect": "allow"},
		{"action": "provider.use", "resource": "blocked", "effect": "deny"},
	}
	if !reflect.DeepEqual(config.Policies, wantPolicies) {
		t.Fatalf("provider policies %v", config.Policies)
	}
	if !slices.Equal(config.Plugins, []string{filepath.Join(runtimeRoot, "plugin")}) || string(config.Formatter) != "false" || string(config.Snapshots) != "false" {
		t.Fatalf("Kingdom settings plugins=%v formatter=%s snapshots=%s", config.Plugins, config.Formatter, config.Snapshots)
	}
}

func TestServiceEnvironmentReadsTheUsersConfigDirectoryOverride(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	override := filepath.Join(root, "my-opencode")
	writeTestFile(t, filepath.Join(override, "opencode.json"), `{"provider":{"local":{"options":{"baseURL":"override"}}}}`)
	writeTestFile(t, filepath.Join(root, "xdg-config", "opencode", "opencode.json"), `{"provider":{"ignored":{}}}`)
	name := "OPENCODE_CONFIG_DIR"
	if runtime.GOOS == "windows" {
		name = strings.ToLower(name)
	}
	env, err := serviceEnvironment([]string{"XDG_CONFIG_HOME=" + filepath.Join(root, "xdg-config"), name + "=my-opencode"}, root, filepath.Join(root, "runtime"))
	if err != nil {
		t.Fatal(err)
	}
	inline := serviceEnvValue(env, "OPENCODE_CONFIG_CONTENT")
	if !strings.Contains(inline, `"override"`) || strings.Contains(inline, "ignored") {
		t.Fatalf("inline configuration %s", inline)
	}
	if got := serviceEnvValue(env, "OPENCODE_CONFIG_DIR"); got != filepath.Join(root, "runtime", "config") {
		t.Fatalf("config directory %q", got)
	}
}

func TestServiceEnvironmentSkipsConfigurationItCannotRead(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "xdg-config", "opencode", "opencode.json"), `{"provider": {env:BROKEN}}`)
	for _, inline := range []string{"null", "[]", "{bad", "{} trailing"} {
		env, err := serviceEnvironment([]string{"XDG_CONFIG_HOME=" + filepath.Join(root, "xdg-config"), "OPENCODE_CONFIG_CONTENT=" + inline}, root, filepath.Join(root, "runtime"))
		if err != nil {
			t.Fatal(err)
		}
		var config map[string]json.RawMessage
		if err := json.Unmarshal([]byte(serviceEnvValue(env, "OPENCODE_CONFIG_CONTENT")), &config); err != nil {
			t.Fatal(err)
		}
		if _, found := config["provider"]; found || string(config["formatter"]) != "false" {
			t.Fatalf("configuration from unreadable sources %v", config)
		}
	}
}

func TestServiceEndpointRejectsUnexpectedAddresses(t *testing.T) {
	t.Parallel()
	for _, line := range []string{`{"url":"http://127.0.0.1:49152"}`, "startup noise"} {
		_, ok := serviceEndpoint(line)
		if ok != strings.Contains(line, "49152") {
			t.Fatalf("unexpected readiness result for %q", line)
		}
	}
	for _, address := range []string{"http://localhost:1234", "http://0.0.0.0:1234", "https://127.0.0.1:1234", "http://127.0.0.1:0", "http://127.0.0.1:1234/path", "http://user:secret@127.0.0.1:1234", "http://127.0.0.1:1234?secret=value"} {
		if _, ok := serviceEndpoint(`{"url":"` + address + `"}`); ok {
			t.Fatalf("accepted unsafe readiness address %s", address)
		}
	}
}

func TestServiceUsesActualGuardianLease(t *testing.T) {
	t.Parallel()
	service, endpoint := serviceFixture(t, nil)
	path := filepath.Join(t.TempDir(), "opencode")
	script := "#!/bin/sh\nprintf '%s\\n' '" + endpoint + "'\ncat >/dev/null\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	service.binaryPath = path
	if _, err := service.Client(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Client(context.Background()); err == nil {
		t.Fatal("guardian-backed service restarted after close")
	}
}

func TestServiceUnprovenLaunchBlocksReplacementAndReportsShutdownFailure(t *testing.T) {
	t.Parallel()
	service, err := NewService(ServiceConfig{RunHomesRoot: testRunHomesRoot(t), WorkDir: t.TempDir(), RuntimeRoot: t.TempDir(), Env: []string{}, Requests: testAuthority(t), Sessions: noSessions{}})
	if err != nil {
		t.Fatal(err)
	}
	defer service.cancel()
	var starts atomic.Int32
	service.runner = serviceRunnerFunc(func(context.Context, processguardian.Command, processguardian.PersistOwnership) (processguardian.Handle, error) {
		starts.Add(1)
		return nil, &processguardian.LaunchError{Cause: errors.New("fixture launch uncertainty"), Result: processguardian.Result{Quiescent: false}}
	})
	for range 2 {
		if _, err := service.Client(context.Background()); err == nil {
			t.Fatal("unproven launch became ready")
		}
	}
	if starts.Load() != 1 {
		t.Fatalf("unproven owner was replaced: %d starts", starts.Load())
	}
	if err := service.Close(); err == nil {
		t.Fatal("uncertain shutdown reported success")
	}
}

func TestServiceEnvironmentOverridesBothPasswordAliasesWithoutArguments(t *testing.T) {
	t.Parallel()
	service, endpoint := serviceFixture(t, nil)
	service.env = append(service.env, "OPENCODE_PASSWORD=old-password", "OPENCODE_SERVER_PASSWORD=old-server-password")
	service.runner = serviceRunnerFunc(func(_ context.Context, command processguardian.Command, _ processguardian.PersistOwnership) (processguardian.Handle, error) {
		values := make(map[string]string)
		for _, entry := range command.Env {
			name, value, _ := strings.Cut(entry, "=")
			values[name] = value
		}
		password := values["OPENCODE_PASSWORD"]
		if len(password) != 64 || values["OPENCODE_SERVER_PASSWORD"] != password {
			t.Fatal("server password aliases do not select the same random credential")
		}
		if strings.Contains(strings.Join(command.Args, " "), password) {
			t.Fatal("server credential leaked in arguments")
		}
		return newServiceTestHandle(endpoint), nil
	})
	if _, err := service.Client(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestServiceCanonicalizesWorkingDirectorySymlinks(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	actual := filepath.Join(root, "actual")
	if err := os.Mkdir(actual, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linked")
	if err := os.Symlink(actual, link); err != nil {
		t.Fatal(err)
	}
	service, err := NewService(ServiceConfig{RunHomesRoot: testRunHomesRoot(t), WorkDir: link, RuntimeRoot: t.TempDir(), Env: []string{}, Requests: testAuthority(t), Sessions: noSessions{}})
	if err != nil {
		t.Fatal(err)
	}
	defer service.cancel()
	expected, err := filepath.EvalSymlinks(actual)
	if err != nil {
		t.Fatal(err)
	}
	if service.workDir != expected {
		t.Fatalf("working directory=%q want %q", service.workDir, expected)
	}
}

func TestServiceModelsRechecksChangedFormattingConfiguration(t *testing.T) {
	t.Parallel()
	var conflicting atomic.Bool
	service, endpoint := serviceFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/info":
			_, _ = io.WriteString(w, `{"version":"2.0.29","pid":123}`)
		case "/api/config":
			formatter := "false"
			if conflicting.Load() {
				formatter = `{"custom":{}}`
			}
			_, _ = fmt.Fprintf(w, `[{"type":"document","info":{"formatter":%s}}]`, formatter)
		case "/api/model", "/api/provider":
			_ = json.NewEncoder(w).Encode(map[string]any{"location": map[string]string{"directory": r.URL.Query().Get("location[directory]")}, "data": []any{}})
		default:
			http.NotFound(w, r)
		}
	})
	var starts atomic.Int32
	service.runner = serviceRunnerFunc(func(context.Context, processguardian.Command, processguardian.PersistOwnership) (processguardian.Handle, error) {
		starts.Add(1)
		return newServiceTestHandle(endpoint), nil
	})
	if _, err := service.Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	conflicting.Store(true)
	var configurationError *ConfigurationError
	if _, err := service.Models(context.Background()); !errors.As(err, &configurationError) {
		t.Fatalf("changed formatter was not rejected: %v", err)
	}
	if starts.Load() != 1 {
		t.Fatalf("configuration read restarted shared service: %d", starts.Load())
	}
}

func TestServiceEnvironmentAcceptsOpenCodeJSONC(t *testing.T) {
	t.Parallel()
	inline := `{
		// OpenCode accepts comments in inline configuration.
		"providers": {
			"private-models": {
				"settings": {
					"baseURL": "http://127.0.0.1:1234/v1", // Preserve provider URL.
					"headers": {"X-Custom": "value",},
					"features": ["one", "two",],
				},
			},
		},
		/* Kingdom's own setting replaces this one. */
		"formatter": {"custom": {"command": ["formatter", "--write",],},},
	}`
	root := t.TempDir()
	env, err := serviceEnvironment([]string{"XDG_CONFIG_HOME=" + root, "OPENCODE_CONFIG_CONTENT=" + inline}, root, filepath.Join(root, "runtime"))
	if err != nil {
		t.Fatalf("valid OpenCode JSONC rejected: %v", err)
	}
	var config struct {
		Providers map[string]struct {
			Settings struct {
				BaseURL  string            `json:"baseURL"`
				Headers  map[string]string `json:"headers"`
				Features []string          `json:"features"`
			} `json:"settings"`
		} `json:"providers"`
		Formatter json.RawMessage `json:"formatter"`
	}
	if err := json.Unmarshal([]byte(serviceEnvValue(env, "OPENCODE_CONFIG_CONTENT")), &config); err != nil {
		t.Fatal(err)
	}
	settings := config.Providers["private-models"].Settings
	if settings.BaseURL != "http://127.0.0.1:1234/v1" || settings.Headers["X-Custom"] != "value" || !reflect.DeepEqual(settings.Features, []string{"one", "two"}) {
		t.Fatalf("inline provider settings changed: %+v", settings)
	}
	if string(config.Formatter) != "false" {
		t.Fatalf("formatter not disabled: %s", config.Formatter)
	}
}

// lateProofHandle reports the guardian's proof only after its delay, or when
// the test releases it.
type lateProofHandle struct {
	*serviceTestHandle
	delay   time.Duration
	release <-chan struct{}
}

func (h lateProofHandle) Wait(ctx context.Context) (processguardian.Result, error) {
	if _, err := h.serviceTestHandle.Wait(ctx); err != nil {
		return processguardian.Result{}, err
	}
	select {
	case <-time.After(h.delay):
	case <-h.release:
	}
	return h.result, nil
}

func TestServiceCloseWaitsForTheGuardiansProof(t *testing.T) {
	t.Parallel()
	service, endpoint := serviceFixture(t, nil)
	const delay = 300 * time.Millisecond
	service.runner = serviceRunnerFunc(func(context.Context, processguardian.Command, processguardian.PersistOwnership) (processguardian.Handle, error) {
		return lateProofHandle{serviceTestHandle: newServiceTestHandle(endpoint), delay: delay}, nil
	})
	if _, err := service.Client(context.Background()); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(started); waited < delay {
		t.Fatalf("close returned after %v, before the guardian's proof", waited)
	}
}

func TestServiceCloseGivesUpOnAStuckGuardianAtItsBudget(t *testing.T) {
	t.Parallel()
	service, endpoint := serviceFixture(t, nil)
	service.stopBudget = 100 * time.Millisecond
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	service.runner = serviceRunnerFunc(func(context.Context, processguardian.Command, processguardian.PersistOwnership) (processguardian.Handle, error) {
		return lateProofHandle{serviceTestHandle: newServiceTestHandle(endpoint), delay: time.Hour, release: release}, nil
	})
	if _, err := service.Client(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := service.Close(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("close of a stuck guardian: %v, want the budget to run out", err)
	}
	if _, err := service.Client(context.Background()); err == nil {
		t.Fatal("closed service started again")
	}
}

// serverBoundHandle ends the server's calls to the gateway when it is
// cancelled, as a stopped server drops its connections.
type serverBoundHandle struct {
	*serviceTestHandle
	onCancel func()
}

func (h serverBoundHandle) Cancel(ctx context.Context) error {
	h.onCancel()
	return h.serviceTestHandle.Cancel(ctx)
}

func TestServiceCloseStopsTheServerWhileItsGatewayCallIsOpen(t *testing.T) {
	t.Parallel()
	service, endpoint := serviceFixture(t, nil)
	service.stopBudget = 2 * time.Second
	body, send := io.Pipe()
	service.runner = serviceRunnerFunc(func(context.Context, processguardian.Command, processguardian.PersistOwnership) (processguardian.Handle, error) {
		return serverBoundHandle{serviceTestHandle: newServiceTestHandle(endpoint), onCancel: func() { _ = send.CloseWithError(errors.New("server stopped")) }}, nil
	})
	if _, err := service.Client(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The server answers "100 Continue" once the handler reads the body, so
	// the call is known to be open in the gateway before Close runs.
	reading := make(chan struct{})
	trace := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{Got100Continue: func() { close(reading) }})
	gateway := service.requests.gateway
	request, err := http.NewRequestWithContext(trace, http.MethodPost, gateway.url()+"/v1/command/invoke", body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+gateway.token)
	request.Header.Set("Expect", "100-continue")
	client := &http.Client{Transport: &http.Transport{ExpectContinueTimeout: time.Minute}}
	call := make(chan struct{})
	go func() {
		defer close(call)
		if response, err := client.Do(request); err == nil {
			_ = response.Body.Close()
		}
	}()
	<-reading
	started := time.Now()
	if err := service.Close(); err != nil {
		t.Fatalf("close with a gateway call open: %v", err)
	}
	if waited := time.Since(started); waited >= service.stopBudget {
		t.Fatalf("close waited %v for the gateway call", waited)
	}
	<-call
}

// OpenCode turns each source's provider lists into provider.use rules, keeps
// every source's rules, and lets later ones win. Kingdom's one inline
// configuration must hold the same rules in the same order.
func TestServiceEnvironmentKeepsProviderRulesOfEverySourceInOrder(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	userConfig := filepath.Join(root, "xdg-config", "opencode")
	explicit := filepath.Join(root, "explicit.json")
	writeTestFile(t, filepath.Join(userConfig, "opencode.json"), `{
		"disabled_providers": ["openai", "azure-cognitive-services"],
		"policies": [{"action": "provider.use", "resource": "hosted", "effect": "deny"}]
	}`)
	writeTestFile(t, explicit, `{
		"disabled_providers": ["anthropic"],
		"enabled_providers": ["hosted", 7],
		"experimental": {"policies": [{"action": "provider.use", "resource": "local", "effect": "allow"}, {"action": "tool.use", "resource": "*", "effect": "deny"}]}
	}`)
	env, err := serviceEnvironment([]string{"XDG_CONFIG_HOME=" + filepath.Join(root, "xdg-config"), "OPENCODE_CONFIG=" + explicit, `OPENCODE_CONFIG_CONTENT={"enabled_providers":[]}`}, root, filepath.Join(root, "runtime"))
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Policies []map[string]string `json:"policies"`
	}
	if err := json.Unmarshal([]byte(serviceEnvValue(env, "OPENCODE_CONFIG_CONTENT")), &config); err != nil {
		t.Fatal(err)
	}
	rule := func(resource, effect string) map[string]string {
		return map[string]string{"action": "provider.use", "resource": resource, "effect": effect}
	}
	want := []map[string]string{
		rule("openai", "deny"), rule("azure", "deny"), rule("hosted", "deny"),
		rule("*", "deny"), rule("hosted", "allow"), rule("anthropic", "deny"), rule("local", "allow"),
		rule("*", "deny"),
	}
	if !reflect.DeepEqual(config.Policies, want) {
		t.Fatalf("provider rules\n got %v\nwant %v", config.Policies, want)
	}
}

// OpenCode replaces {env:} before it reads a {file:} path, and resolves the
// path as Node's path.resolve does against the folder of its file.
func TestServiceEnvironmentResolvesFileReferencesLikeOpenCode(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	userConfig := filepath.Join(root, "xdg-config", "opencode")
	secrets := filepath.Join(root, "R&D secrets")
	writeTestFile(t, filepath.Join(userConfig, "opencode.json"), `{"provider": {"local": {"options": {
		"fromEnv": "{file:{env:SECRETS}/key}",
		"relativeEnv": "{file:keys/{env:KEY_NAME}}",
		"home": "{file:~/key}",
		"plain": "not a {file reference"
	}}}}`)
	env, err := serviceEnvironment([]string{"XDG_CONFIG_HOME=" + filepath.Join(root, "xdg-config"), "SECRETS=" + secrets, "KEY_NAME=local"}, root, filepath.Join(root, "runtime"))
	if err != nil {
		t.Fatal(err)
	}
	inline := serviceEnvValue(env, "OPENCODE_CONFIG_CONTENT")
	var config struct {
		Provider map[string]struct {
			Options map[string]string `json:"options"`
		} `json:"provider"`
	}
	if err := json.Unmarshal([]byte(inline), &config); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"fromEnv":     "{file:" + filepath.Join(secrets, "key") + "}",
		"relativeEnv": "{file:" + filepath.Join(userConfig, "keys", "local") + "}",
		"home":        "{file:~/key}",
		"plain":       "not a {file reference",
	}
	if got := config.Provider["local"].Options; !reflect.DeepEqual(got, want) {
		t.Fatalf("file references\n got %v\nwant %v", got, want)
	}
	// OpenCode reads {file:} paths from the raw text, so they must not be escaped.
	if !strings.Contains(inline, "R&D secrets") {
		t.Fatalf("escaped path in %s", inline)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// testRunHomesRoot is a folder for every project's run homes, so tests never
// touch the user's cache folder.
func testRunHomesRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "homes")
}

// The service keeps its project's run homes in one folder and, at start,
// removes the homes of projects whose state is gone.
func TestServiceKeepsItsRunHomesAndRemovesRemovedProjects(t *testing.T) {
	t.Parallel()
	homes := testRunHomesRoot(t)
	removed := t.TempDir()
	orphan, err := processguardian.ProjectRunHomes(removed, homes)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(removed); err != nil {
		t.Fatal(err)
	}
	runtimeRoot := t.TempDir()
	service, err := NewService(ServiceConfig{RunHomesRoot: homes, WorkDir: t.TempDir(), RuntimeRoot: runtimeRoot, Env: []string{}, Requests: testAuthority(t), Sessions: noSessions{}})
	if err != nil {
		t.Fatal(err)
	}
	service.homeSweep.Wait()
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	own, err := processguardian.ProjectRunHomes(runtimeRoot, homes)
	if err != nil {
		t.Fatal(err)
	}
	if service.runHomes != own || filepath.Dir(own) != homes {
		t.Fatalf("service run homes %s, want the project's folder %s", service.runHomes, own)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("a removed project's run homes stayed after the service started: %v", err)
	}
}
