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

	"golang.org/x/sys/unix"
)

const seatbeltExecutable = "/usr/bin/sandbox-exec"

// Directory and executable filters use parameters so host paths are never
// evaluated as profile source. The kernel denies Mach services, host sockets,
// and process inspection or signals across sandbox boundaries by default. A
// command with HTTPS access also reaches the user's certificate trust agent.
// Rosetta's translation service, com.apple.oahd, is reachable regardless:
// macOS grants it every Intel program on Apple silicon whatever its profile
// says.
const seatbeltBaseProfile = `(version 1)
(deny default)
(allow process-fork)
(allow signal (target same-sandbox))
(allow process-info* (target same-sandbox))
(allow syscall-unix)
(deny syscall-unix (with no-report) (syscall-number SYS_ptrace))
; Identifies the command's processes. No service has this name.
(allow mach-lookup (global-name (param "COMMAND_NAME")))
(allow sysctl-read
  (sysctl-name-prefix "hw.")
  (sysctl-name "kern.osrelease" "kern.ostype" "kern.osversion"
               "kern.osproductversion" "kern.version" "kern.argmax" "kern.hostname" "kern.maxfilesperproc"
               "sysctl.proc_translated"))
; dyld reads the root directory during shared-cache lookup.
(allow file-read-data (literal "/"))
(allow file-read* file-map-executable
  (subpath "/bin") (subpath "/sbin") (subpath "/usr/bin") (subpath "/usr/sbin")
  (subpath "/usr/lib") (subpath "/usr/libexec") (subpath "/System/Library"))
; System daemons are not started. macOS lets no one stop some of them, which
; would leave a command that can never be proven stopped.
(allow process-exec
  (subpath "/bin") (subpath "/sbin") (subpath "/usr/bin") (subpath "/usr/sbin")
  (subpath "/System/Library/Frameworks"))
(deny process-exec (literal "/sbin/launchd"))
(allow file-read* (subpath "/usr/share") (subpath "/private/var/db/timezone"))
; Rosetta's runtime, which Intel programs load on Apple silicon. Its cache of
; translations, which covers the user's other programs, stays hidden.
(allow file-read* (literal "/Library/Apple/usr/libexec/oah/libRosettaRuntime"))
(allow file-read*
  (literal "/dev/null" "/dev/random" "/dev/urandom" "/private/etc/localtime" "/private/etc/hosts"
           "/private/etc/ssl/cert.pem" "/private/etc/ssl/openssl.cnf" "/private/var/select/sh"))
; Apple's make, git, cc and python3 are small programs that start the real ones
; from the active developer tools.
(allow file-read* (literal "/private/var/select/developer_dir" "/private/var/db/xcode_select_link"))
(allow file-read* file-map-executable process-exec
  (subpath "/Library/Developer/CommandLineTools") (subpath "/Applications/Xcode.app"))
(allow file-read-metadata
  (path-ancestors "/Library/Developer/CommandLineTools") (path-ancestors "/Applications/Xcode.app")
  (literal "/usr" "/System" "/var" "/etc" "/dev" "/dev/stdin" "/dev/stdout" "/dev/stderr"))
; A path in /dev/fd names a file the process has already opened.
(allow file-read* file-write-data (subpath "/dev/fd"))
; Python's multiprocessing synchronizes its workers with these. Python chooses
; the names, so commands share them with each other and the host.
(allow ipc-posix-sem (ipc-posix-name-regex #"^/mp-"))
(allow file-write-data (require-all (literal "/dev/null") (vnode-type CHARACTER-DEVICE)))
`

func seatbeltArguments(executable, commandName string, spec SandboxSpec, helperArgs ...string) ([]string, error) {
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
	home, err := filepath.EvalSymlinks(spec.HomeDir)
	if err != nil {
		return nil, fmt.Errorf("resolve Seatbelt home: %w", err)
	}
	if !filepath.IsAbs(workspace) || !filepath.IsAbs(scratch) || !filepath.IsAbs(home) || workspace == "/" || scratch == "/" || home == "/" {
		return nil, fmt.Errorf("Seatbelt workspace, scratch and home need absolute, scoped directories")
	}
	if spec.ProxySocket != "" {
		return nil, fmt.Errorf("Seatbelt requires a loopback TCP broker")
	}
	profile := strings.Builder{}
	profile.WriteString(seatbeltBaseProfile)
	parameters := []string{"-D", "COMMAND_NAME=" + commandName}
	addPathRule := func(operation, filter, path string) {
		key := "PATH_" + strconv.Itoa(len(parameters)/2)
		parameters = append(parameters, "-D", key+"="+path)
		fmt.Fprintf(&profile, "(%s (%s (param %q)))\n", operation, filter, key)
	}
	workspaceAccess := "allow file-read* file-write* file-map-executable process-exec"
	if spec.ReadOnlyWorkspace {
		workspaceAccess = "allow file-read* file-map-executable process-exec"
	}
	addPathRule(workspaceAccess, "subpath", workspace)
	for _, directory := range []string{scratch, home} {
		addPathRule("allow file-read* file-write* file-map-executable process-exec", "subpath", directory)
	}
	if len(spec.WritableNames) > 0 {
		names := make([]string, len(spec.WritableNames))
		for index, name := range spec.WritableNames {
			names[index] = regexp.QuoteMeta(name)
		}
		parameters = append(parameters, "-D", "WRITABLE_PATHS=^"+regexp.QuoteMeta(workspace)+`(/[^/]+)*/(`+strings.Join(names, "|")+`)(/|$)`)
		profile.WriteString("(allow file-write* (regex (param \"WRITABLE_PATHS\")))\n")
	}
	for _, root := range spec.ToolchainRoots {
		addPathRule("allow file-read* file-map-executable process-exec", "subpath", root)
	}
	for _, hidden := range spec.HiddenPaths {
		addPathRule("deny file-read* file-map-executable process-exec", "subpath", hidden)
	}
	// Path resolution stats every parent of an allowed root. This grants the
	// parents' metadata without exposing their entries.
	for _, root := range slices.Concat([]string{workspace, scratch, home}, spec.ToolchainRoots) {
		addPathRule("allow file-read-metadata", "path-ancestors", root)
	}
	// Protected paths are checked after allowed roots. Seatbelt applies the last
	// matching rule. Reserve these names even before the workspace contains them.
	reserved := `/(\.[Gg][Ii][Tt]|\.[Kk][Ii][Nn][Gg][Dd][Oo][Mm]|\.[Oo][Pp][Ee][Nn][Cc][Oo][Dd][Ee]|[Oo][Pp][Ee][Nn][Cc][Oo][Dd][Ee]\.[Jj][Ss][Oo][Nn][Cc]?)(/|$)`
	parameters = append(parameters, "-D", "RESERVED_PATHS=^"+regexp.QuoteMeta(workspace)+`(/[^/]+)*`+reserved)
	profile.WriteString("(deny file-read* file-write* file-map-executable process-exec (regex (param \"RESERVED_PATHS\")))\n")
	if spec.InboundPort != nil {
		// FSEvents is out of reach: it reports changes anywhere on this Mac.
		// Node's fsevents module would leave a server's file watcher silently
		// dead, so it is hidden and the watcher polls.
		profile.WriteString("(deny file-read* file-map-executable (regex #\"/node_modules/fsevents(/|$)\"))\n")
	}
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
	var ports []int
	if spec.ProxyURL != "" {
		address, err := seatbeltBrokerAddress(spec.ProxyURL)
		if err != nil {
			return nil, err
		}
		ports = append(ports, address.Port)
	}
	for _, grant := range spec.LoopbackPorts {
		ports = append(ports, grant.Port)
	}
	if len(ports) > 0 || spec.InboundPort != nil {
		// Seatbelt grants a port only on "localhost", which is every address
		// of this Mac. The guardian keeps each port held on every IPv4 and
		// IPv6 address until the command is proven stopped, and the port's
		// owner listens on loopback.
		profile.WriteString("(allow system-socket (require-all (socket-domain AF_INET) (socket-type SOCK_STREAM)))\n")
		for _, port := range ports {
			fmt.Fprintf(&profile, "(allow network-outbound (remote tcp4 \"localhost:%d\"))\n", port)
		}
	}
	if len(spec.HostPorts) > 0 {
		// An allowed app may listen on ::1 alone, as a dev server that
		// resolves localhost to IPv6 does, so its port is granted on both
		// loopback addresses. The app owns the port; Kingdom holds nothing.
		profile.WriteString("(allow system-socket (require-all (socket-domain AF_INET) (socket-type SOCK_STREAM)))\n")
		profile.WriteString("(allow system-socket (require-all (socket-domain AF_INET6) (socket-type SOCK_STREAM)))\n")
		for _, port := range spec.HostPorts {
			fmt.Fprintf(&profile, "(allow network-outbound (remote tcp \"localhost:%d\"))\n", port)
		}
	}
	if spec.Chromium {
		// The browser registers this service and its helpers look it up. The
		// gate execs sandbox-exec, the helper and the browser in turn, so the
		// browser runs with this process's ID and no other service matches.
		fmt.Fprintf(&profile, "(allow mach-register mach-lookup (global-name \"org.chromium.Chromium.MachPortRendezvousServer.%d\"))\n", os.Getpid())
	}
	if inbound := spec.InboundPort; inbound != nil {
		// The command listens on its port itself, on either loopback
		// address: a browser may try ::1 first for localhost. The grant
		// admits every address, and Seatbelt cannot filter connections by
		// peer, so the guardian holds the port on every other address.
		profile.WriteString("(allow system-socket (require-all (socket-domain AF_INET6) (socket-type SOCK_STREAM)))\n")
		fmt.Fprintf(&profile, "(allow network-bind network-inbound (local tcp \"localhost:%d\"))\n", inbound.Port)
		fmt.Fprintf(&profile, "(allow network-outbound (remote tcp \"localhost:%d\"))\n", inbound.Port)
	}
	if spec.ProxyURL != "" {
		// Programs that use the system's certificate verification, such as
		// Go, ask the user's trust agent. Apple's base profile grants it to
		// every sandboxed process.
		profile.WriteString("(allow mach-lookup (global-name \"com.apple.trustd.agent\"))\n")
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
	commandName := seatbeltCommandName(spec.GuardID)
	argv, err := seatbeltArguments(executable, commandName, *spec.Command.Sandbox)
	if err != nil {
		return err
	}
	env, err := seatbeltEnvironment(spec.Command.Env, spec.Command.Sandbox.Path, spec.Command.Sandbox.ScratchDir, spec.Command.Sandbox.HomeDir)
	if err != nil {
		return err
	}
	env = append(env, spec.Command.Sandbox.Environment...)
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
			return fmt.Errorf("loopback network proxy is unavailable on this macOS host: %w", probeErr)
		}
		env = append(env, proxyEnvironment(proxy, true)...)
	}
	if env, err = appendSandboxVariables(env, spec.Command.Sandbox.Variables); err != nil {
		return err
	}
	if err := prepareSeatbeltExecDescriptors(execStatus.Fd(), spec.ExtraFiles); err != nil {
		return err
	}
	argv = append(argv, "launch", commandName, spec.Command.Path)
	argv = append(argv, spec.Command.Args...)
	return syscall.Exec(seatbeltExecutable, argv, env)
}

func seatbeltEnvironment(inherited, path []string, scratch, home string) ([]string, error) {
	scratch, err := filepath.EvalSymlinks(scratch)
	if err != nil {
		return nil, err
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return nil, err
	}
	env := append(ShellLocaleEnvironment(inherited), "PATH="+strings.Join(sandboxPath(path), ":"),
		"TMPDIR="+scratch, "TMP="+scratch, "TEMP="+scratch)
	return append(env, sandboxHomeEnvironment(home)...), nil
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
		if len(args) < 3 {
			return fmt.Errorf("missing command name or shell executable")
		}
		status := os.NewFile(commandExecStatusFD, "seatbelt-exec-status")
		defer status.Close()
		// The helper needs the pipe to verify Seatbelt and report readiness.
		// Only stdio and the command's extra files belong in the managed
		// shell's descriptor table.
		if _, err := unix.FcntlInt(status.Fd(), unix.F_SETFD, unix.FD_CLOEXEC); err != nil {
			return fmt.Errorf("close Seatbelt readiness pipe on shell exec: %w", err)
		}
		if err := verifySeatbeltMembership(args[1]); err != nil {
			return err
		}
		if _, err := status.Write([]byte{'S'}); err != nil {
			return err
		}
		if err := syscall.Exec(args[2], args[2:], os.Environ()); err != nil {
			_, _ = status.Write([]byte{'F'})
			return err
		}
	case "probe":
		if len(args) < 6 {
			return fmt.Errorf("incomplete Seatbelt probe")
		}
		return verifySeatbeltProbe(args[1:])
	case "probe-network":
		if len(args) != 3 {
			return fmt.Errorf("incomplete Seatbelt network probe")
		}
		return verifySeatbeltNetwork(args[1], args[2:])
	case "probe-processes":
		return runSeatbeltProcessProbe()
	default:
		return fmt.Errorf("unknown helper operation")
	}
	return nil
}

// verifySeatbeltMembership confirms from inside that this process carries its
// command's name, and so will everything it starts.
func verifySeatbeltMembership(name string) error {
	query, err := newSeatbeltProcessQuery(name)
	if err == nil && !query.member(os.Getpid()) {
		err = fmt.Errorf("the command's sandbox name is missing")
	}
	if err != nil {
		return fmt.Errorf("%w: %w", errSeatbeltProcessTracking, err)
	}
	return nil
}

var errSeatbeltProcessTracking = errors.New("process tracking was not verified")

// runSeatbeltProcessProbe leaves its process group through a child, reports that
// child, and waits to be stopped. Both also end when Kingdom closes their input.
func runSeatbeltProcessProbe() error {
	detached := exec.Command("/bin/cat")
	detached.Stdin = os.Stdin
	detached.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := detached.Start(); err != nil {
		return err
	}
	fmt.Println(detached.Process.Pid)
	return detached.Wait()
}

// probeSeatbeltProcesses checks from outside what stopping a command relies on:
// its processes are found, also after they detach, and are gone once stopped.
func probeSeatbeltProcesses(ctx context.Context, executable string, spec SandboxSpec, env []string) error {
	guardID, err := newRandomHex(16)
	if err != nil {
		return err
	}
	argv, err := seatbeltArguments(executable, seatbeltCommandName(guardID), spec, "probe-processes")
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = spec.Workspace, env
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var detached int
	_, err = fmt.Fscan(output, &detached)
	if err == nil {
		err = verifySeatbeltProcesses(guardID, cmd, detached)
	} else {
		go cmd.Wait()
	}
	if err != nil {
		return fmt.Errorf("%w: %w", errSeatbeltProcessTracking, err)
	}
	return nil
}

func verifySeatbeltProcesses(guardID string, cmd *exec.Cmd, detached int) error {
	first := cmd.Process.Pid
	identity, identityErr := processIdentityToken(first)
	go cmd.Wait()
	query, err := newSeatbeltProcessQuery(seatbeltCommandName(guardID))
	if err := errors.Join(identityErr, err); err != nil {
		return err
	}
	scan, err := query.scan(0)
	if err != nil {
		return err
	}
	if !slices.Contains(scan.members, first) || !slices.Contains(scan.members, detached) || slices.Contains(scan.members, os.Getpid()) {
		return fmt.Errorf("the command's processes were not told apart from others")
	}
	ownership := Ownership{ChildPID: first, ChildIdentityToken: identity, TreeID: first, TreeIdentityToken: macOSSandboxToken + guardID}
	return terminateAcknowledgedTree(ownership, time.Second, time.Second)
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
	scratch, home := filepath.Join(root, "scratch"), filepath.Join(root, "home")
	for _, directory := range []string{workspace, scratch, home} {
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
	spec := SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: home, ProtectedPaths: []string{protected}}
	probeArgs := []string{"probe", workspace, protected, outside, "", blocked.Addr().String()}
	if proxy {
		allowed, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			return err
		}
		defer allowed.Close()
		spec.ProxyURL = "http://probe:probe@" + allowed.Addr().String()
		probeArgs[4] = allowed.Addr().String()
	}
	argv, err := seatbeltArguments(executable, seatbeltCommandName("probe"), spec, probeArgs...)
	if err != nil {
		return err
	}
	env, err := seatbeltEnvironment(nil, nil, scratch, home)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = workspace, env
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("macOS Seatbelt capability probe failed: %w %s", err, strings.TrimSpace(string(output)))
	}
	if err := probeSeatbeltProcesses(ctx, executable, spec, env); err != nil {
		return fmt.Errorf("macOS Seatbelt capability probe failed: %w", err)
	}
	return nil
}

// Request preflight verifies the host's sandbox capabilities. At launch the
// actual profile must also admit this command's broker and no other loopback
// port.
func probeSeatbeltLaunchNetwork(ctx context.Context, argv, env []string, endpoint *net.TCPAddr) error {
	other, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return err
	}
	defer other.Close()
	args := slices.Concat(argv[1:], []string{"probe-network", endpoint.String(), other.Addr().String()})
	cmd := exec.CommandContext(ctx, argv[0], args...)
	cmd.Env = env
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("verify Seatbelt command broker: %w %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func verifySeatbeltProbe(args []string) error {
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
