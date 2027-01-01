package processguardian

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const linuxSandboxHome = "/run/kingdom-sandbox/home"

var linuxRuntimeDirectories = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32"}
var linuxRuntimeFiles = []string{
	"/etc/alternatives", "/etc/fonts", "/etc/hosts", "/etc/ld.so.cache", "/etc/ld.so.conf", "/etc/nsswitch.conf", "/etc/localtime", "/etc/os-release", "/etc/ssl/certs",
	"/etc/pki/tls/certs/ca-bundle.crt", "/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
}

func bubblewrapExecutable() (string, error) {
	var found bool
	for _, path := range []string{"/usr/bin/bwrap", "/bin/bwrap", "/usr/local/bin/bwrap"} {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			found = true
			version := exec.Command(path, "--version")
			version.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
			output, err := version.Output()
			if err == nil && supportedBubblewrapVersion(string(output)) {
				return path, nil
			}
		}
	}
	if !found {
		return "", fmt.Errorf("Bubblewrap was not found in system executable directories; install Bubblewrap 0.12 or newer")
	}
	return "", fmt.Errorf("Bubblewrap 0.12 or newer is required for safe bind mount destinations")
}

func supportedBubblewrapVersion(output string) bool {
	// Older releases resolved mount destinations through paths writable by a
	// concurrent workspace process. FD source binds alone do not fix that.
	name, version, found := strings.Cut(strings.TrimSpace(output), " ")
	parts := strings.Split(version, ".")
	if !found || name != "bubblewrap" || len(parts) < 2 {
		return false
	}
	major, majorErr := strconv.ParseUint(parts[0], 10, 32)
	minor, minorErr := strconv.ParseUint(parts[1], 10, 32)
	return majorErr == nil && minorErr == nil && (major > 0 || minor >= 12)
}

func linuxSandboxPlan(executable string, command Command) ([]string, linuxSandboxPayload, []*os.File, error) {
	spec := command.Sandbox
	workspace, err := canonicalLinuxDirectory(spec.Workspace)
	if err != nil {
		return nil, linuxSandboxPayload{}, nil, fmt.Errorf("resolve Bubblewrap workspace: %w", err)
	}
	if workspace != filepath.Clean(spec.Workspace) {
		return nil, linuxSandboxPayload{}, nil, fmt.Errorf("Bubblewrap workspace must use its canonical path")
	}
	directory, err := canonicalLinuxDirectory(command.Dir)
	if err != nil || !withinLinuxRoot(workspace, directory) {
		return nil, linuxSandboxPayload{}, nil, fmt.Errorf("Bubblewrap command directory is outside its workspace")
	}
	for _, guarded := range slices.Concat(linuxRuntimeDirectories, []string{"/dev", "/proc", "/etc", "/run", "/tmp"}) {
		if withinLinuxRoot(workspace, guarded) || (guarded != "/tmp" && withinLinuxRoot(guarded, workspace)) {
			return nil, linuxSandboxPayload{}, nil, fmt.Errorf("Bubblewrap workspace overlaps reserved runtime path %q", guarded)
		}
	}
	scratch, err := canonicalLinuxDirectory(spec.ScratchDir)
	if err != nil || scratch != filepath.Clean(spec.ScratchDir) {
		return nil, linuxSandboxPayload{}, nil, fmt.Errorf("Bubblewrap scratch directory must use its canonical path")
	}
	home, err := canonicalLinuxDirectory(spec.HomeDir)
	if err != nil || home != filepath.Clean(spec.HomeDir) {
		return nil, linuxSandboxPayload{}, nil, fmt.Errorf("Bubblewrap home directory must use its canonical path")
	}
	for _, private := range []string{scratch, home} {
		if withinLinuxRoot(workspace, private) || withinLinuxRoot(private, workspace) {
			return nil, linuxSandboxPayload{}, nil, fmt.Errorf("Bubblewrap scratch or home directory overlaps its workspace")
		}
	}
	// The request's commands share its scratch as their temporary directory,
	// and the run's commands share its home. /tmp stays private to each
	// command, because a workspace under /tmp gets its mount points there.

	workspaceFile, err := pinLinuxSandboxWorkspace(workspace)
	if err != nil {
		return nil, linuxSandboxPayload{}, nil, err
	}
	defer func() { closeFiles(workspaceFile) }()
	layout, err := linuxWorkspaceMasks(workspaceFile, workspace, directory, spec)
	if err != nil {
		return nil, linuxSandboxPayload{}, nil, err
	}
	protectedPaths := slices.Concat(spec.ProtectedPaths, spec.ConfiguredProtectedPaths)
	args := []string{
		"--unshare-user", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--unshare-net",
		"--disable-userns", "--cap-drop", "ALL", "--die-with-parent", "--new-session", "--as-pid-1",
		"--proc", "/proc", "--dev", "/dev",
		"--perms", "01777", "--tmpfs", "/tmp",
		"--bind", home, linuxSandboxHome, "--bind", scratch, linuxSandboxTemporary,
		"--clearenv", "--info-fd", "6", "--seccomp", "8", "--chdir", directory,
	}
	for _, path := range linuxRuntimeDirectories {
		link, err := os.Readlink(path)
		if err == nil {
			target := link
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(path), target)
			}
			if !withinLinuxRoot("/usr", target) {
				return nil, linuxSandboxPayload{}, nil, fmt.Errorf("system runtime path %q has an unsupported symlink target", path)
			}
			args = append(args, "--symlink", link, path)
		} else {
			if err := verifyLinuxReadMount(path, protectedPaths); err != nil {
				return nil, linuxSandboxPayload{}, nil, err
			}
			args = append(args, "--ro-bind-try", path, path)
		}
	}
	for _, path := range linuxRuntimeFiles {
		if err := verifyLinuxReadMount(path, protectedPaths); err != nil {
			return nil, linuxSandboxPayload{}, nil, err
		}
		args = append(args, "--ro-bind-try", path, path)
	}
	for _, root := range spec.ToolchainRoots {
		canonical, err := canonicalLinuxDirectory(root)
		if err != nil {
			return nil, linuxSandboxPayload{}, nil, fmt.Errorf("resolve Bubblewrap toolchain root %q: %w", root, err)
		}
		if canonical == "/tmp" {
			return nil, linuxSandboxPayload{}, nil, fmt.Errorf("Bubblewrap toolchain cannot replace the private /tmp directory")
		}
		for _, reserved := range slices.Concat([]string{workspace, "/proc", "/dev", "/run"}, protectedPaths) {
			if withinLinuxRoot(canonical, reserved) || withinLinuxRoot(reserved, canonical) {
				return nil, linuxSandboxPayload{}, nil, fmt.Errorf("Bubblewrap toolchain path overlaps protected path %q", reserved)
			}
		}
		if err := verifyLinuxReadMount(canonical, protectedPaths); err != nil {
			return nil, linuxSandboxPayload{}, nil, err
		}
		args = append(args, "--ro-bind", canonical, canonical)
	}
	for _, hidden := range spec.HiddenPaths {
		if _, err := os.Stat(hidden); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		canonical, err := canonicalLinuxDirectory(hidden)
		if err != nil {
			return nil, linuxSandboxPayload{}, nil, fmt.Errorf("resolve hidden Bubblewrap path %q: %w", hidden, err)
		}
		args = append(args, "--tmpfs", canonical, "--remount-ro", canonical)
	}
	payload := linuxSandboxPayload{
		Path: command.Path, Args: command.Args, Dir: directory,
		Env: []string{
			"PATH=" + strings.Join(sandboxPath(spec.Path), ":"), "PWD=" + directory,
			"GOFLAGS=-buildvcs=false", // The workspace's Git metadata is masked.
			"TMPDIR=" + linuxSandboxTemporary, "TMP=" + linuxSandboxTemporary, "TEMP=" + linuxSandboxTemporary,
		},
	}
	payload.Env = append(payload.Env, sandboxHomeEnvironment(linuxSandboxHome)...)
	payload.Env = append(payload.Env, spec.Environment...)
	payload.Env = append(payload.Env, ShellLocaleEnvironment(command.Env)...)
	if spec.ProxyURL != "" || spec.ProxySocket != "" {
		proxy, err := url.Parse(spec.ProxyURL)
		if err != nil || proxy.Scheme != "http" || proxy.Hostname() != "127.0.0.1" || proxy.Port() == "" || proxy.User == nil || !filepath.IsAbs(spec.ProxySocket) {
			return nil, linuxSandboxPayload{}, nil, fmt.Errorf("Bubblewrap proxy requires a private host socket and an authenticated sandbox loopback URL")
		}
		port, err := strconv.Atoi(proxy.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, linuxSandboxPayload{}, nil, fmt.Errorf("Bubblewrap proxy URL has an invalid port")
		}
		payload.Relays = append(payload.Relays, port)
		payload.targets = append(payload.targets, linuxRelayTarget{network: "unix", address: spec.ProxySocket})
		payload.Env = append(payload.Env, proxyEnvironment(spec.ProxyURL, true)...)
	}
	if payload.Env, err = appendSandboxVariables(payload.Env, spec.Variables); err != nil {
		return nil, linuxSandboxPayload{}, nil, err
	}
	// The namespace has its own loopback. Each granted host port is served
	// there by a relay to exactly that port on the host's IPv4 loopback.
	for _, grant := range spec.LoopbackPorts {
		payload.Relays = append(payload.Relays, grant.Port)
		payload.targets = append(payload.targets, linuxRelayTarget{network: "tcp4", address: net.JoinHostPort("127.0.0.1", strconv.Itoa(grant.Port))})
	}
	for _, port := range spec.HostPorts {
		payload.Relays = append(payload.Relays, port)
		payload.targets = append(payload.targets, linuxRelayTarget{network: "tcp4", address: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))})
	}
	if spec.InboundPort != nil {
		payload.Inbound = spec.InboundPort.Port
	}
	mountArgs, binds, files, err := linuxSandboxWorkspaceBinds(workspaceFile, workspace, spec.ReadOnlyWorkspace, layout.pins, layout.writable)
	if err != nil {
		return nil, linuxSandboxPayload{}, nil, err
	}
	payload.Binds = binds
	args = append(args, mountArgs...)
	args = append(args, layout.masks...)
	args = append(args, "--ro-bind", executable, linuxSandboxInit, "--remount-ro", "/", "--", linuxSandboxInit, HiddenSandboxMode)
	workspaceFile = nil // transferred to the caller in files
	return args, payload, files, nil
}

func canonicalLinuxDirectory(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("directory is not absolute")
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("path is not a directory")
	}
	return path, nil
}

func withinLinuxRoot(root, target string) bool {
	if !filepath.IsAbs(root) || !filepath.IsAbs(target) {
		return false
	}
	relative, err := filepath.Rel(root, target)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, "../")
}

// linuxWorkspaceLayout is how the workspace appears in the sandbox: masks
// are Bubblewrap arguments applied after every bind, pins are the ancestors
// of masked paths, and writable are the folders of a read-only workspace
// that stay writable.
type linuxWorkspaceLayout struct {
	masks    []string
	pins     []string
	writable []string
}

func linuxWorkspaceMasks(workspaceFile *os.File, workspace, directory string, spec *SandboxSpec) (linuxWorkspaceLayout, error) {
	protected := slices.Concat(spec.ProtectedPaths, spec.ConfiguredProtectedPaths)
	required := make(map[string]bool, len(spec.ConfiguredProtectedPaths))
	for _, path := range spec.ConfiguredProtectedPaths {
		required[filepath.Clean(path)] = true
	}
	slices.Sort(protected)
	masks := make(map[string]uint32, len(protected))
	for _, path := range protected {
		path = filepath.Clean(path)
		if withinLinuxRoot(path, workspace) {
			return linuxWorkspaceLayout{}, fmt.Errorf("Bubblewrap workspace is inside protected path %q", path)
		}
		if !withinLinuxRoot(workspace, path) || coveredByLinuxMask(masks, path) {
			continue
		}
		relative, err := filepath.Rel(workspace, path)
		if err != nil {
			return linuxWorkspaceLayout{}, err
		}
		mode, err := linuxProtectedPathMode(workspaceFile, relative)
		if errors.Is(err, fs.ErrNotExist) {
			if required[path] {
				return linuxWorkspaceLayout{}, fmt.Errorf("configured protected Bubblewrap path %q is missing inside the writable workspace", path)
			}
			// A missing project-only name contains no live host state. A
			// Bubblewrap mask would create that name in the host workspace.
			continue
		}
		if err != nil {
			return linuxWorkspaceLayout{}, fmt.Errorf("inspect protected Bubblewrap path %q: %w", path, err)
		}
		if mode == unix.S_IFLNK && !required[path] {
			continue // scanLinuxWorkspace explains why a link needs no mask.
		}
		if mode != unix.S_IFDIR && mode != unix.S_IFREG {
			return linuxWorkspaceLayout{}, fmt.Errorf("protected Bubblewrap path %q is not a regular file or directory", path)
		}
		masks[path] = mode
	}
	mounts, err := linuxMountBoundaries()
	if err != nil {
		return linuxWorkspaceLayout{}, err
	}
	nestedMounts := make(map[string]bool)
	for _, mount := range mounts {
		if mount.path != workspace && withinLinuxRoot(workspace, mount.path) {
			nestedMounts[mount.path] = true
		}
	}
	writable, err := scanLinuxWorkspace(workspaceFile, workspace, spec.ReservedNames, spec.WritableNames, masks, nestedMounts)
	if err != nil {
		return linuxWorkspaceLayout{}, err
	}
	for path := range nestedMounts {
		if !coveredByLinuxMask(masks, path) {
			return linuxWorkspaceLayout{}, linuxProjectionMountError(workspace, path)
		}
	}
	if coveredByLinuxMask(masks, directory) {
		return linuxWorkspaceLayout{}, fmt.Errorf("Bubblewrap command directory %q is inside a protected workspace path", directory)
	}
	paths := slices.Sorted(maps.Keys(masks))
	var args []string
	for _, path := range paths {
		if masks[path] == unix.S_IFDIR {
			args = append(args, "--tmpfs", path, "--remount-ro", path)
		} else {
			args = append(args, "--ro-bind", "/dev/null", path)
		}
	}
	// A masked mountpoint cannot be replaced, but a writable ancestor could
	// still be renamed. Self-bind each ancestor to pin its directory entry
	// while preserving regular writes beneath it.
	set := make(map[string]bool)
	for _, path := range paths {
		for ancestor := filepath.Dir(path); ancestor != workspace; ancestor = filepath.Dir(ancestor) {
			set[ancestor] = true
		}
	}
	return linuxWorkspaceLayout{masks: args, pins: slices.Sorted(maps.Keys(set)), writable: writable}, nil
}

func linuxProtectedPathMode(workspaceFile *os.File, relative string) (uint32, error) {
	parent := workspaceFile
	if directory := filepath.Dir(relative); directory != "." {
		var err error
		parent, err = openLinuxMountDirectory(workspaceFile, directory)
		if err != nil {
			return 0, err
		}
		defer parent.Close()
	}
	var stat unix.Stat_t
	err := unix.Fstatat(int(parent.Fd()), filepath.Base(relative), &stat, unix.AT_SYMLINK_NOFOLLOW)
	return stat.Mode & unix.S_IFMT, err
}

func coveredByLinuxMask(masks map[string]uint32, path string) bool {
	for {
		if _, ok := masks[path]; ok {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}

// scanLinuxWorkspace checks the workspace's entries, adds reserved names to
// the masks, and returns the folders named writable that no mask covers and
// no other writable folder holds.
func scanLinuxWorkspace(workspaceFile *os.File, workspace string, reserved, writableNames []string, masks map[string]uint32, nestedMounts map[string]bool) ([]string, error) {
	type inode struct{ device, number uint64 }
	type linkCount struct {
		path  string
		seen  uint64
		total uint64
	}
	links := map[inode]linkCount{}
	var writable []string
	// Walk through the pinned object even if the host names it differently
	// during preparation. The trailing dot means the walk opens the directory
	// itself rather than treating the proc descriptor link as a leaf.
	scanRoot := fmt.Sprintf("/proc/self/fd/%d/.", workspaceFile.Fd())
	err := filepath.WalkDir(scanRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(scanRoot, path)
		if err != nil {
			return err
		}
		path = filepath.Join(workspace, relative)
		if relative == "." {
			return nil
		}
		if _, masked := masks[path]; !masked && slices.Contains(reserved, strings.ToLower(entry.Name())) {
			switch {
			case entry.IsDir():
				masks[path] = unix.S_IFDIR
			case entry.Type().IsRegular():
				masks[path] = unix.S_IFREG
			case entry.Type()&os.ModeSymlink != 0:
				// A link holds no content of its own. What it leads to is masked,
				// visible, or missing in the sandbox like for any other path.
			default:
				return fmt.Errorf("protected Bubblewrap path %q is not a regular file or directory", path)
			}
		}
		if mode, masked := masks[path]; masked {
			if (mode == unix.S_IFDIR && !entry.IsDir()) || (mode == unix.S_IFREG && !entry.Type().IsRegular()) {
				return fmt.Errorf("protected Bubblewrap path %q changed its type during preparation", path)
			}
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if nestedMounts[path] {
			return linuxProjectionMountError(workspace, path)
		}
		switch {
		case entry.IsDir():
			if slices.Contains(writableNames, entry.Name()) && !slices.ContainsFunc(writable, func(folder string) bool { return withinLinuxRoot(folder, path) }) {
				writable = append(writable, path)
			}
			return nil
		case entry.Type()&os.ModeSymlink != 0:
			return nil
		case entry.Type().IsRegular():
			info, err := entry.Info()
			if err != nil {
				return err
			}
			stat, ok := info.Sys().(*syscall.Stat_t)
			if !ok {
				return fmt.Errorf("inspect file identity for %q", path)
			}
			if stat.Nlink > 1 {
				key := inode{device: uint64(stat.Dev), number: stat.Ino}
				count := links[key]
				count.path = path
				count.total = uint64(stat.Nlink)
				count.seen++
				links[key] = count
			}
			return nil
		default:
			return fmt.Errorf("workspace contains a special file %q", path)
		}
	})
	if err != nil {
		return nil, fmt.Errorf("check Bubblewrap workspace inputs: %w", err)
	}
	for _, count := range links {
		if count.seen != count.total {
			return nil, fmt.Errorf("Bubblewrap workspace file %q has a hard link outside the visible workspace", count.path)
		}
	}
	return writable, nil
}

func verifyLinuxReadMount(path string, protected []string) error {
	canonical, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resolve Bubblewrap read-only mount %q: %w", path, err)
	}
	for _, reserved := range protected {
		resolved, err := linuxPathWithMissingSuffix(reserved)
		if err != nil {
			return fmt.Errorf("resolve protected Bubblewrap path %q: %w", reserved, err)
		}
		if withinLinuxRoot(canonical, resolved) || withinLinuxRoot(resolved, canonical) {
			return fmt.Errorf("Bubblewrap read-only mount %q overlaps protected path %q", path, reserved)
		}
	}
	mounts, err := linuxMountBoundaries()
	if err != nil {
		return err
	}
	for _, mount := range mounts {
		if mount.path == canonical {
			if mount.sourceRoot != "/" {
				return fmt.Errorf("Bubblewrap read-only mount %q is a host bind alias", canonical)
			}
		} else if withinLinuxRoot(canonical, mount.path) {
			return linuxProjectionMountError(canonical, mount.path)
		}
	}
	return nil
}

func linuxPathWithMissingSuffix(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", err
	}
	resolved, err = linuxPathWithMissingSuffix(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(path)), nil
}

type linuxMountBoundary struct {
	path       string
	sourceRoot string
}

func linuxMountBoundaries() ([]linuxMountBoundary, error) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, fmt.Errorf("inspect Bubblewrap filesystem mount boundaries: %w", err)
	}
	var mounts []linuxMountBoundary
	unescape := strings.NewReplacer("\\040", " ", "\\011", "\t", "\\012", "\n", "\\134", "\\")
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		mounts = append(mounts, linuxMountBoundary{path: unescape.Replace(fields[4]), sourceRoot: fields[3]})
	}
	return mounts, nil
}

func linuxProjectionMountError(root, path string) error {
	return fmt.Errorf("Bubblewrap filesystem projection %q contains a host mount at %q", root, path)
}

// Bubblewrap reads a classic BPF program from fd 8. Restrict sockets to
// isolated IP families and prevent access to the trusted namespace init's
// private descriptors. Refuse ABIs that would reinterpret syscall numbers.
func linuxSandboxFilterProgram() ([]unix.SockFilter, error) {
	var architecture uint32
	switch runtime.GOARCH {
	case "amd64":
		architecture = unix.AUDIT_ARCH_X86_64
	case "arm64":
		architecture = unix.AUDIT_ARCH_AARCH64
	default:
		return nil, fmt.Errorf("Bubblewrap sandbox is unsupported on Linux %s", runtime.GOARCH)
	}
	const (
		loadWord  = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		jumpEqual = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		jumpBits  = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
		andBits   = unix.BPF_ALU | unix.BPF_AND | unix.BPF_K
		ret       = unix.BPF_RET | unix.BPF_K
		deny      = unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)
	)
	instructions := []unix.SockFilter{
		{Code: loadWord, K: 4},
		{Code: jumpEqual, Jt: 1, K: architecture},
		{Code: ret, K: unix.SECCOMP_RET_KILL_PROCESS},
		{Code: loadWord},
	}
	if runtime.GOARCH == "amd64" {
		instructions = append(instructions, unix.SockFilter{Code: jumpBits, Jf: 1, K: 0x40000000}, unix.SockFilter{Code: ret, K: deny})
	}
	for _, syscallNumber := range []uint32{
		unix.SYS_PTRACE, unix.SYS_PIDFD_GETFD, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV,
		unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER,
	} {
		instructions = append(instructions, unix.SockFilter{Code: jumpEqual, Jf: 1, K: syscallNumber}, unix.SockFilter{Code: ret, K: deny})
	}
	instructions = append(instructions,
		unix.SockFilter{Code: jumpEqual, Jf: 5, K: unix.SYS_SOCKET},
		unix.SockFilter{Code: loadWord, K: 16},
		unix.SockFilter{Code: jumpEqual, Jt: 2, K: unix.AF_INET},
		unix.SockFilter{Code: jumpEqual, Jt: 1, K: unix.AF_INET6},
		unix.SockFilter{Code: ret, K: deny},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW},
		// A connected AF_UNIX datagram socket can still address a different
		// pathname. Local stream and seqpacket pairs retain ordinary internal
		// IPC without introducing a route to filesystem sockets.
		unix.SockFilter{Code: jumpEqual, Jf: 8, K: unix.SYS_SOCKETPAIR},
		unix.SockFilter{Code: loadWord, K: 16},
		unix.SockFilter{Code: jumpEqual, Jt: 1, K: unix.AF_UNIX},
		unix.SockFilter{Code: ret, K: deny},
		unix.SockFilter{Code: loadWord, K: 24},
		unix.SockFilter{Code: andBits, K: 0x0f}, // SOCK_TYPE_MASK strips flags such as SOCK_CLOEXEC.
		unix.SockFilter{Code: jumpEqual, Jt: 2, K: unix.SOCK_STREAM},
		unix.SockFilter{Code: jumpEqual, Jt: 1, K: unix.SOCK_SEQPACKET},
		unix.SockFilter{Code: ret, K: deny},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW},
	)
	return instructions, nil
}

func linuxSandboxFilter() (*os.File, error) {
	instructions, err := linuxSandboxFilterProgram()
	if err != nil {
		return nil, err
	}
	fd, err := unix.MemfdCreate("kingdom-bubblewrap-seccomp", unix.MFD_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("create Bubblewrap syscall filter: %w", err)
	}
	filter := os.NewFile(uintptr(fd), "kingdom-bubblewrap-seccomp")
	if err := binary.Write(filter, binary.LittleEndian, instructions); err != nil {
		_ = filter.Close()
		return nil, err
	}
	if _, err := filter.Seek(0, io.SeekStart); err != nil {
		_ = filter.Close()
		return nil, err
	}
	return filter, nil
}
