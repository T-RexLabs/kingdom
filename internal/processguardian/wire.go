package processguardian

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type wireSpec struct {
	Version           string  `json:"version"`
	GuardID           string  `json:"guard_id"`
	Capability        string  `json:"capability"`
	RuntimeRoot       string  `json:"runtime_root"`
	Durable           bool    `json:"durable"`
	CancelGraceMS     int64   `json:"cancel_grace_ms"`
	CancelForceMS     int64   `json:"cancel_force_ms"`
	Command           Command `json:"command"`
	BrokerReservation []byte  `json:"broker_reservation,omitempty"`
	// ExtraFiles counts the Command.ExtraFiles the guardian inherited.
	ExtraFiles int `json:"extra_files,omitempty"`
}

type wireStatus struct {
	Type      string    `json:"type"`
	Ownership Ownership `json:"ownership,omitempty"`
	Result    Result    `json:"result,omitempty"`
	Error     string    `json:"error,omitempty"`
}

func newRandomHex(bytesLen int) (string, error) {
	buf := make([]byte, bytesLen)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func writeFrame(w io.Writer, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(payload) == 0 || len(payload) > maxWireBytes {
		return fmt.Errorf("guardian frame length %d is invalid", len(payload))
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(payload)))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	_, err = w.Write(payload)
	return err
}

func readFrame(r io.Reader, value any) error {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	length := binary.BigEndian.Uint32(header[:])
	if length == 0 || length > maxWireBytes {
		return fmt.Errorf("guardian frame length %d is invalid", length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if decoder.More() {
		return fmt.Errorf("guardian frame contains trailing JSON")
	}
	return nil
}

func readControl(control io.Reader) (byte, error) {
	var value [1]byte
	_, err := io.ReadFull(control, value[:])
	return value[0], err
}

func validateWireSpec(spec wireSpec) error {
	if spec.Version != "v1" {
		return fmt.Errorf("unsupported guardian wire version %q", spec.Version)
	}
	if len(spec.GuardID) != 32 || len(spec.Capability) != 64 {
		return fmt.Errorf("invalid guardian identity")
	}
	if strings.TrimSpace(spec.Command.Path) == "" {
		return fmt.Errorf("guardian command path is required")
	}
	if spec.CancelGraceMS <= 0 || spec.CancelForceMS <= 0 {
		return fmt.Errorf("guardian cancellation periods must be positive")
	}
	if spec.ExtraFiles < 0 || spec.ExtraFiles > maxCommandExtraFiles {
		return fmt.Errorf("guardian command has %d extra files, at most %d are supported", spec.ExtraFiles, maxCommandExtraFiles)
	}
	if spec.Command.Sandbox != nil {
		return validateSandboxSpec(spec.Command)
	}
	return nil
}

func validateSandboxSpec(command Command) error {
	sandbox := command.Sandbox
	if !filepath.IsAbs(sandbox.Workspace) || !filepath.IsAbs(sandbox.ScratchDir) || !filepath.IsAbs(sandbox.HomeDir) || !filepath.IsAbs(command.Dir) {
		return fmt.Errorf("sandbox workspace, scratch, home, and working directory must be absolute")
	}
	for _, private := range []string{sandbox.ScratchDir, sandbox.HomeDir} {
		if pathInside(sandbox.Workspace, private) || pathInside(private, sandbox.Workspace) {
			return fmt.Errorf("sandbox scratch and home must be outside the workspace")
		}
	}
	if pathInside(sandbox.ScratchDir, sandbox.HomeDir) || pathInside(sandbox.HomeDir, sandbox.ScratchDir) {
		return fmt.Errorf("sandbox scratch and home must be separate")
	}
	if !pathInside(sandbox.Workspace, command.Dir) {
		return fmt.Errorf("sandbox working directory must be in the workspace")
	}
	for _, paths := range [][]string{sandbox.ProtectedPaths, sandbox.ConfiguredProtectedPaths, sandbox.ToolchainRoots, sandbox.Path, sandbox.HiddenPaths} {
		for _, path := range paths {
			if !filepath.IsAbs(path) || filepath.Clean(path) != path {
				return fmt.Errorf("sandbox path must be absolute and clean")
			}
		}
	}
	for _, path := range sandbox.Path {
		if strings.ContainsRune(path, filepath.ListSeparator) {
			return fmt.Errorf("sandbox PATH folder contains a list separator")
		}
	}
	if err := validateToolchainEnvironment(sandbox); err != nil {
		return err
	}
	seenVariables := map[string]bool{}
	for _, variable := range sandbox.Variables {
		name, _, found := strings.Cut(variable, "=")
		if !found || !variableName(name) || strings.ContainsRune(variable, 0) || seenVariables[strings.ToUpper(name)] {
			return fmt.Errorf("sandbox variable %q must be a distinct NAME=value entry", name)
		}
		seenVariables[strings.ToUpper(name)] = true
	}
	for _, hidden := range sandbox.HiddenPaths {
		inside := false
		for _, root := range sandbox.ToolchainRoots {
			if relative, err := filepath.Rel(root, hidden); err == nil && relative != "." && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				inside = true
			}
		}
		if !inside {
			return fmt.Errorf("sandbox hidden path must be inside a toolchain root")
		}
	}
	for _, name := range sandbox.ReservedNames {
		if !singlePathComponent(name) {
			return fmt.Errorf("sandbox reserved name must be a single path component")
		}
	}
	if len(sandbox.WritableNames) > 0 && !sandbox.ReadOnlyWorkspace {
		return fmt.Errorf("sandbox writable names need a read-only workspace")
	}
	for index, name := range sandbox.WritableNames {
		if !singlePathComponent(name) || slices.Contains(sandbox.WritableNames[:index], name) {
			return fmt.Errorf("sandbox writable name %q must be a distinct single path component", name)
		}
	}
	if sandbox.ProxySocket != "" && (!filepath.IsAbs(sandbox.ProxySocket) || sandbox.ProxyURL == "") {
		return fmt.Errorf("sandbox proxy socket requires an absolute path and a proxy URL")
	}
	brokerPort := 0
	if sandbox.ProxyURL != "" {
		endpoint, err := url.Parse(sandbox.ProxyURL)
		if err != nil || endpoint.Scheme != "http" || endpoint.Hostname() != "127.0.0.1" || endpoint.User == nil ||
			endpoint.Path != "" || endpoint.RawQuery != "" || endpoint.Fragment != "" {
			return fmt.Errorf("invalid sandbox proxy endpoint")
		}
		password, present := endpoint.User.Password()
		port, err := strconv.ParseUint(endpoint.Port(), 10, 16)
		if err != nil || port == 0 || endpoint.User.Username() == "" || !present || password == "" {
			return fmt.Errorf("invalid sandbox proxy port or credentials")
		}
		brokerPort = int(port)
	}
	if len(sandbox.LoopbackPorts) > maxLoopbackPorts {
		return fmt.Errorf("sandbox has %d loopback ports, at most %d are supported", len(sandbox.LoopbackPorts), maxLoopbackPorts)
	}
	// Ports come from ReserveLoopbackPort. Privileged ports would need a
	// capability the Linux namespace init does not have.
	for index, grant := range sandbox.LoopbackPorts {
		if grant.Port < 1024 || grant.Port > 65535 || grant.Port == brokerPort ||
			slices.ContainsFunc(sandbox.LoopbackPorts[:index], func(other LoopbackPort) bool { return other.Port == grant.Port }) {
			return fmt.Errorf("sandbox loopback port %d must be a distinct unprivileged TCP port other than the broker's", grant.Port)
		}
	}
	if len(sandbox.HostPorts) > maxHostPorts {
		return fmt.Errorf("sandbox has %d host ports, at most %d are supported", len(sandbox.HostPorts), maxHostPorts)
	}
	// The Linux namespace init relays each port without the capability a
	// privileged port needs.
	for index, port := range sandbox.HostPorts {
		if port < 1024 || port > 65535 || port == brokerPort || slices.Contains(sandbox.HostPorts[:index], port) ||
			slices.ContainsFunc(sandbox.LoopbackPorts, func(grant LoopbackPort) bool { return grant.Port == port }) {
			return fmt.Errorf("sandbox host port %d must be a distinct unprivileged TCP port other than the broker's and the loopback ports", port)
		}
	}
	if inbound := sandbox.InboundPort; inbound != nil && (slices.Contains(sandbox.HostPorts, inbound.Port) || inbound.Port < 1024 || inbound.Port > 65535 || inbound.Port == brokerPort ||
		slices.ContainsFunc(sandbox.LoopbackPorts, func(grant LoopbackPort) bool { return grant.Port == inbound.Port })) {
		return fmt.Errorf("sandbox inbound port %d must be an unprivileged TCP port other than the broker's and the loopback ports", inbound.Port)
	}
	return nil
}

// variableName is a portable environment variable name: letters, digits and
// underscores, not starting with a digit.
func variableName(name string) bool {
	if name == "" || (name[0] >= '0' && name[0] <= '9') {
		return false
	}
	return strings.Trim(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_") == ""
}

func singlePathComponent(name string) bool {
	return name != "" && name != "." && name != ".." && filepath.Base(name) == name && !strings.ContainsAny(name, "/\\")
}

// pathInside reports whether path is root or inside it.
func pathInside(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// toolchainVariables check the variables a command's toolchains may set:
// where a toolchain or version manager is, fixed settings, and how its JVMs reach the
// command's proxy.
var toolchainVariables = map[string]func(sandbox *SandboxSpec, value string) bool{
	"JAVA_HOME":              inToolchainRoot,
	"UV_PYTHON_INSTALL_DIR":  inToolchainRoot,
	"UV_PYTHON_DOWNLOADS":    fixedValue("never"),
	"PYENV_ROOT":             inToolchainRoot,
	"RBENV_ROOT":             inToolchainRoot,
	"NODENV_ROOT":            inToolchainRoot,
	"GOENV_ROOT":             inToolchainRoot,
	"JENV_ROOT":              inToolchainRoot,
	"GRADLE_OPTS":            fixedValue("-Dorg.gradle.daemon=false"),
	"JAVA_TOOL_OPTIONS":      javaAgentOptions,
	"MAVEN_ARGS":             mavenProxySettings,
	"KINGDOM_PROXY_USER":     proxyCredential(func(user *url.Userinfo) string { return user.Username() }),
	"KINGDOM_PROXY_PASSWORD": proxyCredential(func(user *url.Userinfo) string { password, _ := user.Password(); return password }),
}

func validateToolchainEnvironment(sandbox *SandboxSpec) error {
	seen := map[string]bool{}
	for _, entry := range sandbox.Environment {
		name, value, _ := strings.Cut(entry, "=")
		valid, known := toolchainVariables[name]
		if !known || seen[name] {
			return fmt.Errorf("sandbox toolchain variable %q is not allowed", name)
		}
		seen[name] = true
		if !valid(sandbox, value) {
			return fmt.Errorf("sandbox toolchain variable %s has an unsupported value", name)
		}
	}
	return nil
}

func inToolchainRoot(sandbox *SandboxSpec, path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path &&
		slices.ContainsFunc(sandbox.ToolchainRoots, func(root string) bool { return pathInside(root, path) })
}

func fixedValue(want string) func(*SandboxSpec, string) bool {
	return func(_ *SandboxSpec, value string) bool { return value == want }
}

// javaAgentOptions loads only an agent jar from a toolchain root, in the
// form JavaAgentOptions writes.
func javaAgentOptions(sandbox *SandboxSpec, value string) bool {
	jar, _, _ := strings.Cut(strings.TrimPrefix(value, "-javaagent:"), " ")
	return sandbox.ProxyURL != "" && value == JavaAgentOptions(jar) && strings.HasSuffix(jar, ".jar") && inToolchainRoot(sandbox, jar)
}

// mavenProxySettings names a Maven settings file directly in the command's
// temporary folder, in the form MavenSettingsArguments writes. The name is
// os.CreateTemp's maven-proxy-<digits>.xml, so Maven, which splits the
// variable on spaces, gets no other argument.
func mavenProxySettings(sandbox *SandboxSpec, value string) bool {
	name := filepath.Base(strings.TrimPrefix(value, "-gs "))
	digits, found := strings.CutSuffix(strings.TrimPrefix(name, "maven-proxy-"), ".xml")
	return sandbox.ProxyURL != "" && value == MavenSettingsArguments(sandbox.ScratchDir, name) &&
		found && digits != "" && strings.Trim(digits, "0123456789") == ""
}

// proxyCredential repeats a part of the command's proxy credential for tools
// that can't read it from HTTPS_PROXY.
func proxyCredential(part func(*url.Userinfo) string) func(*SandboxSpec, string) bool {
	return func(sandbox *SandboxSpec, value string) bool {
		endpoint, err := url.Parse(sandbox.ProxyURL)
		return sandbox.ProxyURL != "" && err == nil && endpoint.User != nil && value != "" && value == part(endpoint.User)
	}
}
