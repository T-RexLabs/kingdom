package processguardian

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const seatbeltExecutable = "/usr/bin/sandbox-exec"

// Directory and executable filters use parameters so host paths are never
// evaluated as profile source. The kernel denies Mach services, host sockets,
// and process inspection or signals across sandbox boundaries by default.
const seatbeltBaseProfile = `(version 1)
(deny default)
(allow process-fork)
(allow signal (target same-sandbox))
(allow process-info* (target same-sandbox))
(allow syscall-unix)
(deny syscall-unix (with no-report)
  (syscall-number SYS_setsid SYS_setpgid SYS_ptrace))
(deny syscall-unix (with no-report) (with errno ENOSYS) (syscall-number SYS_posix_spawn))
(allow sysctl-read
  (sysctl-name-prefix "hw.")
  (sysctl-name "kern.osrelease" "kern.ostype" "kern.osversion"
               "kern.osproductversion" "kern.version" "kern.argmax" "kern.hostname" "kern.maxfilesperproc"))
; dyld reads the root directory during shared-cache lookup.
(allow file-read-data (literal "/"))
(allow file-read* file-map-executable process-exec
  (subpath "/bin") (subpath "/sbin") (subpath "/usr/bin") (subpath "/usr/sbin")
  (subpath "/usr/lib") (subpath "/usr/libexec") (subpath "/System/Library"))
(allow file-read*
  (literal "/dev/null" "/dev/random" "/dev/urandom" "/private/etc/localtime"
           "/private/etc/ssl/cert.pem" "/private/etc/ssl/openssl.cnf" "/private/var/select/sh"))
(allow file-write-data (require-all (literal "/dev/null") (vnode-type CHARACTER-DEVICE)))
`

func seatbeltArguments(executable string, spec SandboxSpec, helperArgs ...string) ([]string, error) {
	workspace, err := filepath.EvalSymlinks(spec.Workspace)
	if err != nil {
		return nil, fmt.Errorf("resolve Seatbelt workspace: %w", err)
	}
	if workspace != spec.Workspace {
		return nil, fmt.Errorf("Seatbelt workspace no longer resolves to its claimed path")
	}
	scratch, err := filepath.EvalSymlinks(spec.ScratchDir)
	if err != nil {
		return nil, fmt.Errorf("resolve Seatbelt scratch: %w", err)
	}
	if !filepath.IsAbs(workspace) || !filepath.IsAbs(scratch) || workspace == "/" || scratch == "/" {
		return nil, fmt.Errorf("Seatbelt workspace and scratch need absolute, scoped directories")
	}
	if spec.ProxySocket != "" {
		return nil, fmt.Errorf("Seatbelt requires a loopback TCP broker")
	}
	profile := strings.Builder{}
	profile.WriteString(seatbeltBaseProfile)
	var parameters []string
	addPathRule := func(operation, filter, path string) {
		key := "PATH_" + strconv.Itoa(len(parameters)/2)
		parameters = append(parameters, "-D", key+"="+path)
		fmt.Fprintf(&profile, "(%s (%s (param %q)))\n", operation, filter, key)
	}
	for _, directory := range []string{workspace, scratch} {
		addPathRule("allow file-read* file-write* file-map-executable process-exec", "subpath", directory)
	}
	for _, root := range spec.ToolchainRoots {
		addPathRule("allow file-read* file-map-executable process-exec", "subpath", root)
	}
	// Path resolution stats every parent of an allowed root. This grants the
	// parents' metadata without exposing their entries.
	for _, root := range slices.Concat([]string{workspace, scratch}, spec.ToolchainRoots) {
		addPathRule("allow file-read-metadata", "path-ancestors", root)
	}
	// Protected paths are checked after allowed roots. Seatbelt applies the last
	// matching rule. Reserve these names even before the workspace contains them.
	reserved := `/(\.[Gg][Ii][Tt]|\.[Kk][Ii][Nn][Gg][Dd][Oo][Mm]|\.[Oo][Pp][Ee][Nn][Cc][Oo][Dd][Ee]|[Oo][Pp][Ee][Nn][Cc][Oo][Dd][Ee]\.[Jj][Ss][Oo][Nn][Cc]?)(/|$)`
	parameters = append(parameters, "-D", "RESERVED_PATHS=^"+regexp.QuoteMeta(workspace)+`(/[^/]+)*`+reserved)
	profile.WriteString("(deny file-read* file-write* file-map-executable process-exec (regex (param \"RESERVED_PATHS\")))\n")
	pinned := make(map[string]bool)
	protectAncestors := func(path string) {
		for ancestor := filepath.Dir(path); withinSeatbeltRoot(workspace, ancestor); ancestor = filepath.Dir(ancestor) {
			if pinned[ancestor] {
				break
			}
			pinned[ancestor] = true
			addPathRule("deny file-write-unlink file-write-create", "literal", ancestor)
			if ancestor == workspace {
				break
			}
		}
	}
	for _, path := range spec.ProtectedPaths {
		addPathRule("deny file-read* file-write* file-map-executable process-exec", "subpath", path)
		protectAncestors(path)
	}
	addPathRule("allow file-read* file-map-executable process-exec", "literal", executable)
	addPathRule("deny file-write*", "literal", executable)
	protectAncestors(executable)
	profile.WriteString("(deny file-link)\n")
	if spec.ProxyURL != "" {
		address, err := seatbeltBrokerAddress(spec.ProxyURL)
		if err != nil {
			return nil, err
		}
		// Seatbelt's "localhost" is any address assigned to this machine. A
		// version that cannot compile and enforce an exact address must refuse
		// the networked command, even if its offline profile is available.
		profile.WriteString("(allow system-socket (require-all (socket-domain AF_INET) (socket-type SOCK_STREAM)))\n")
		fmt.Fprintf(&profile, "(allow network-outbound (remote tcp4 %q))\n", address.String())
	}
	argv := []string{seatbeltExecutable, "-p", profile.String()}
	argv = append(argv, parameters...)
	argv = append(argv, executable, HiddenSandboxMode)
	return append(argv, helperArgs...), nil
}

func withinSeatbeltRoot(root, path string) bool {
	return path == root || strings.HasPrefix(path, root+string(os.PathSeparator))
}

func seatbeltBrokerAddress(proxy string) (*net.TCPAddr, error) {
	endpoint, err := url.Parse(proxy)
	if err != nil || endpoint.Scheme != "http" || endpoint.Hostname() != "127.0.0.1" || endpoint.Path != "" || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" {
		return nil, fmt.Errorf("Seatbelt broker must be an HTTP endpoint on IPv4 loopback")
	}
	port, err := strconv.ParseUint(endpoint.Port(), 10, 16)
	if err != nil || port == 0 {
		return nil, fmt.Errorf("Seatbelt broker requires a valid TCP port")
	}
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(port)}, nil
}

func execSandboxedUnixGate(spec wireSpec, execStatus *os.File) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return err
	}
	argv, err := seatbeltArguments(executable, *spec.Command.Sandbox)
	if err != nil {
		return err
	}
	env, err := seatbeltEnvironment(spec.Command.Env, spec.Command.Sandbox.ToolchainRoots, spec.Command.Sandbox.ScratchDir)
	if err != nil {
		return err
	}
	if err := os.Chdir(spec.Command.Dir); err != nil {
		return fmt.Errorf("enter Seatbelt working directory: %w", err)
	}
	// Check the directory actually opened by chdir. The caller's directory path
	// may have been replaced since admission, and os.Getwd can use $PWD.
	directory, err := syscall.Getwd()
	if err != nil {
		return fmt.Errorf("inspect Seatbelt working directory: %w", err)
	}
	if !withinSeatbeltRoot(spec.Command.Sandbox.Workspace, directory) {
		return fmt.Errorf("Seatbelt working directory is outside the claimed workspace")
	}
	if proxy := spec.Command.Sandbox.ProxyURL; proxy != "" {
		address, err := seatbeltBrokerAddress(proxy)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		probeErr := probeSeatbeltLaunchNetwork(ctx, argv, env, address)
		cancel()
		if probeErr != nil {
			return fmt.Errorf("exact loopback HTTPS broker is unavailable on this macOS host: %w", probeErr)
		}
		env = append(env, "HTTPS_PROXY="+proxy, "https_proxy="+proxy)
	}
	if err := prepareSeatbeltExecDescriptors(execStatus.Fd()); err != nil {
		return err
	}
	argv = append(argv, "launch", spec.Command.Path)
	argv = append(argv, spec.Command.Args...)
	return syscall.Exec(seatbeltExecutable, argv, env)
}

func seatbeltEnvironment(inherited, toolchains []string, scratch string) ([]string, error) {
	scratch, err := filepath.EvalSymlinks(scratch)
	if err != nil {
		return nil, err
	}
	directories := []struct{ name, leaf string }{
		{"HOME", "home"}, {"TMPDIR", "tmp"}, {"TMP", "tmp"}, {"TEMP", "tmp"},
		{"XDG_CACHE_HOME", "cache"}, {"XDG_CONFIG_HOME", "config"},
		{"XDG_DATA_HOME", "data"}, {"XDG_STATE_HOME", "state"},
	}
	var path []string
	for _, toolchain := range toolchains {
		path = append(path, filepath.Join(toolchain, "bin"), toolchain)
	}
	path = append(path, "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	env := append(ShellLocaleEnvironment(inherited), "PATH="+strings.Join(path, ":"))
	for _, directory := range directories {
		path := filepath.Join(scratch, directory.leaf)
		if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("prepare Seatbelt %s: %w", directory.name, err)
		}
		env = append(env, directory.name+"="+path)
	}
	return env, nil
}

func dispatchSandboxHelper(args []string) int {
	if err := runSeatbeltHelper(args); err != nil {
		fmt.Fprintln(os.Stderr, "Seatbelt:", err)
		return 1
	}
	return 0
}

func runSeatbeltHelper(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing helper operation")
	}
	switch args[0] {
	case "launch":
		if len(args) < 2 {
			return fmt.Errorf("missing shell executable")
		}
		if unix.Getpgrp() != os.Getpid() {
			return fmt.Errorf("shell gate does not own its process group")
		}
		status := os.NewFile(4, "seatbelt-exec-status")
		defer status.Close()
		// The helper needs the pipe to verify Seatbelt and report readiness.
		// Only stdio belongs in the managed shell's descriptor table.
		if _, err := unix.FcntlInt(status.Fd(), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
			return fmt.Errorf("close Seatbelt readiness pipe on shell exec: %w", err)
		}
		if err := verifySeatbeltGroupRestriction(); err != nil {
			return err
		}
		if _, err := status.Write([]byte{'S'}); err != nil {
			return err
		}
		if err := syscall.Exec(args[1], args[1:], os.Environ()); err != nil {
			_, _ = status.Write([]byte{'F'})
			return err
		}
	case "probe":
		if len(args) < 6 {
			return fmt.Errorf("incomplete Seatbelt probe")
		}
		return verifySeatbeltProbe(args[1:])
	case "probe-network":
		if len(args) != 4 {
			return fmt.Errorf("incomplete Seatbelt network probe")
		}
		return verifySeatbeltNetwork(args[1], args[2:])
	case "probe-descendant":
		return verifySeatbeltDescendantRestriction()
	default:
		return fmt.Errorf("unknown helper operation")
	}
	return nil
}

func verifySeatbeltGroupRestriction() error {
	if err := verifySeatbeltSpawnDenied(); err != nil {
		return err
	}
	// setsid would return EPERM in the group leader even without Seatbelt. A
	// normal fork/exec child is not the leader, so this checks real enforcement.
	child := exec.Command(os.Args[0], HiddenSandboxMode, "probe-descendant")
	if output, err := child.CombinedOutput(); err != nil {
		return fmt.Errorf("Seatbelt descendant probe: %w %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func verifySeatbeltDescendantRestriction() error {
	if unix.Getpgrp() == os.Getpid() {
		return fmt.Errorf("descendant probe is already a process-group leader")
	}
	if err := unix.Setpgid(0, unix.Getpgrp()); !seatbeltDenied(err) {
		return fmt.Errorf("setpgid denial was not verified: %v", err)
	}
	if _, err := unix.Setsid(); !seatbeltDenied(err) {
		return fmt.Errorf("setsid denial was not verified: %v", err)
	}
	return nil
}

func verifySeatbeltSpawnDenied() error {
	// XNU's posix_spawn can change a child's process group atomically, so it
	// must be denied independently of setpgid and setsid. Use a valid no-op
	// executable to distinguish denial from an invalid native request. ENOSYS
	// selects the fork/exec fallback in runtimes that have one. libuv built with
	// assertions, as in official Node.js releases, aborts instead.
	path, err := unix.BytePtrFromString("/usr/bin/true")
	if err != nil {
		return err
	}
	argv := [...]*byte{path, nil}
	env := [...]*byte{nil}
	var pid int32
	_, _, errno := syscall.Syscall6(unix.SYS_POSIX_SPAWN, uintptr(unsafe.Pointer(&pid)), uintptr(unsafe.Pointer(path)), 0,
		uintptr(unsafe.Pointer(&argv[0])), uintptr(unsafe.Pointer(&env[0])), 0)
	if errno == 0 && pid > 0 {
		_, _ = unix.Wait4(int(pid), nil, 0, nil)
	}
	if errno != unix.ENOSYS {
		return fmt.Errorf("posix_spawn denial was not verified: %v", errno)
	}
	return nil
}

func seatbeltDenied(err error) bool {
	return errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES)
}

func probeSandbox(ctx context.Context, executable string) error {
	return probeSeatbelt(ctx, executable, false)
}

func probeSandboxProxy(ctx context.Context, executable string) error {
	return probeSeatbelt(ctx, executable, true)
}

func probeSeatbelt(ctx context.Context, executable string, proxy bool) error {
	executable, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return fmt.Errorf("resolve Seatbelt probe executable: %w", err)
	}
	root, err := os.MkdirTemp("", "kingdom-seatbelt-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	workspace := filepath.Join(root, "workspace")
	scratch := filepath.Join(root, "scratch")
	for _, directory := range []string{workspace, scratch} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			return err
		}
	}
	protected := filepath.Join(workspace, "protected", "data")
	if err := os.Mkdir(filepath.Dir(protected), 0o700); err != nil {
		return err
	}
	outside := filepath.Join(root, "outside")
	for _, path := range []string{protected, outside} {
		if err := os.WriteFile(path, []byte("sandbox probe"), 0o600); err != nil {
			return err
		}
	}
	blocked, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer blocked.Close()
	spec := SandboxSpec{Workspace: workspace, ScratchDir: scratch, ProtectedPaths: []string{protected}}
	probeArgs := []string{"probe", workspace, protected, outside, "", blocked.Addr().String()}
	if proxy {
		allowed, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			return err
		}
		defer allowed.Close()
		alternate, err := seatbeltNonloopbackProbe(ctx, allowed.Addr().(*net.TCPAddr).Port)
		if err != nil {
			return err
		}
		defer alternate.Close()
		spec.ProxyURL = "http://probe:probe@" + allowed.Addr().String()
		probeArgs[4] = allowed.Addr().String()
		probeArgs = append(probeArgs, alternate.Addr().String())
	}
	argv, err := seatbeltArguments(executable, spec, probeArgs...)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = workspace
	cmd.Env, err = seatbeltEnvironment(nil, nil, scratch)
	if err != nil {
		return err
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("macOS Seatbelt capability probe failed: %w %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// Request preflight verifies the host's sandbox capabilities. At launch the
// actual profile must also admit only this command's reserved broker endpoint.
func probeSeatbeltLaunchNetwork(ctx context.Context, argv, env []string, endpoint *net.TCPAddr) error {
	alternate, err := seatbeltNonloopbackProbe(ctx, endpoint.Port)
	if err != nil {
		return err
	}
	defer alternate.Close()
	other, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return err
	}
	defer other.Close()
	args := slices.Concat(argv[1:], []string{"probe-network", endpoint.String(), other.Addr().String(), alternate.Addr().String()})
	cmd := exec.CommandContext(ctx, argv[0], args...)
	cmd.Env = env
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("verify Seatbelt command broker: %w %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func seatbeltNonloopbackProbe(ctx context.Context, port int) (*net.TCPListener, error) {
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: time.Second}
	for _, address := range addresses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		network, ok := address.(*net.IPNet)
		if !ok || network.IP.To4() == nil || network.IP.IsLoopback() || network.IP.IsUnspecified() {
			continue
		}
		listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: network.IP, Port: port})
		if err != nil {
			continue
		}
		// Verify the host can reach this particular listener. An unavailable
		// peer cannot establish that Seatbelt denied the connection.
		connection, err := dialer.DialContext(ctx, "tcp4", listener.Addr().String())
		if err == nil {
			_ = connection.Close()
			return listener, nil
		}
		_ = listener.Close()
	}
	return nil, fmt.Errorf("cannot verify exact Seatbelt proxy scoping without a reachable non-loopback IPv4 interface")
}

func verifySeatbeltProbe(args []string) error {
	if err := verifySeatbeltGroupRestriction(); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(args[0], "write-test"), nil, 0o600); err != nil {
		return fmt.Errorf("workspace write: %w", err)
	}
	for _, path := range args[1:3] {
		if _, err := os.ReadFile(path); !seatbeltDenied(err) {
			return fmt.Errorf("file denial was not verified: %v", err)
		}
		if err := os.WriteFile(path, nil, 0o600); !seatbeltDenied(err) {
			return fmt.Errorf("file write denial was not verified: %v", err)
		}
	}
	if err := os.Rename(filepath.Dir(args[1]), filepath.Join(args[0], "moved")); !seatbeltDenied(err) {
		return fmt.Errorf("protected ancestor rename denial was not verified: %v", err)
	}
	if err := os.Link(filepath.Join(args[0], "write-test"), filepath.Join(args[0], "hardlink")); !seatbeltDenied(err) {
		return fmt.Errorf("hardlink creation denial was not verified: %v", err)
	}
	if err := os.WriteFile(filepath.Join(args[0], "Opencode.JSONC"), nil, 0o600); !seatbeltDenied(err) {
		return fmt.Errorf("reserved file creation denial was not verified: %v", err)
	}
	return verifySeatbeltNetwork(args[3], args[4:])
}

func verifySeatbeltNetwork(allowed string, blocked []string) error {
	if allowed != "" {
		broker, err := net.DialTimeout("tcp4", allowed, time.Second)
		if err != nil {
			return fmt.Errorf("broker connection: %w", err)
		}
		_ = broker.Close()
	}
	for _, endpoint := range blocked {
		other, err := net.DialTimeout("tcp4", endpoint, time.Second)
		if other != nil {
			_ = other.Close()
		}
		if !seatbeltDenied(err) {
			return fmt.Errorf("host endpoint denial was not verified: %v", err)
		}
	}
	return nil
}
