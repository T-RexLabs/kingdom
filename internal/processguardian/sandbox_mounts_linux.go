package processguardian

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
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
var linuxRuntimeFiles = []string{"/etc/ld.so.cache", "/etc/ld.so.conf", "/etc/nsswitch.conf", "/etc/localtime", "/etc/os-release", "/etc/ssl/certs"}

func bubblewrapExecutable() (string, error) {
	for _, path := range []string{"/usr/bin/bwrap", "/bin/bwrap", "/usr/local/bin/bwrap"} {
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return path, nil
		}
	}
	return "", fmt.Errorf("Bubblewrap was not found in system executable directories; install the bubblewrap package")
}

func linuxSandboxPlan(executable string, command Command) ([]string, linuxSandboxPayload, error) {
	spec := command.Sandbox
	workspace, err := canonicalLinuxDirectory(spec.Workspace)
	if err != nil {
		return nil, linuxSandboxPayload{}, fmt.Errorf("resolve Bubblewrap workspace: %w", err)
	}
	if workspace != filepath.Clean(spec.Workspace) {
		return nil, linuxSandboxPayload{}, fmt.Errorf("Bubblewrap workspace must use its canonical path")
	}
	directory, err := canonicalLinuxDirectory(command.Dir)
	if err != nil || !withinLinuxRoot(workspace, directory) {
		return nil, linuxSandboxPayload{}, fmt.Errorf("Bubblewrap command directory is outside its workspace")
	}
	for _, guarded := range slices.Concat(linuxRuntimeDirectories, []string{"/dev", "/proc", "/etc", "/run", "/tmp"}) {
		if withinLinuxRoot(workspace, guarded) || (guarded != "/tmp" && withinLinuxRoot(guarded, workspace)) {
			return nil, linuxSandboxPayload{}, fmt.Errorf("Bubblewrap workspace overlaps reserved runtime path %q", guarded)
		}
	}
	maskArgs, err := linuxWorkspaceMasks(workspace, spec.ProtectedPaths)
	if err != nil {
		return nil, linuxSandboxPayload{}, err
	}
	args := []string{
		"--unshare-user", "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--unshare-net",
		"--disable-userns", "--cap-drop", "ALL", "--die-with-parent", "--new-session", "--as-pid-1",
		"--proc", "/proc", "--dev", "/dev",
		"--perms", "01777", "--tmpfs", "/tmp", "--perms", "0700", "--tmpfs", linuxSandboxHome,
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
				return nil, linuxSandboxPayload{}, fmt.Errorf("system runtime path %q has an unsupported symlink target", path)
			}
			args = append(args, "--symlink", link, path)
		} else {
			if err := verifyLinuxReadMount(path, spec.ProtectedPaths); err != nil {
				return nil, linuxSandboxPayload{}, err
			}
			args = append(args, "--ro-bind-try", path, path)
		}
	}
	for _, path := range linuxRuntimeFiles {
		if err := verifyLinuxReadMount(path, spec.ProtectedPaths); err != nil {
			return nil, linuxSandboxPayload{}, err
		}
		args = append(args, "--ro-bind-try", path, path)
	}
	var paths []string
	for _, root := range spec.ToolchainRoots {
		canonical, err := canonicalLinuxDirectory(root)
		if err != nil {
			return nil, linuxSandboxPayload{}, fmt.Errorf("resolve Bubblewrap toolchain root %q: %w", root, err)
		}
		if strings.Contains(canonical, ":") {
			return nil, linuxSandboxPayload{}, fmt.Errorf("Bubblewrap toolchain path contains a PATH separator")
		}
		if canonical == "/tmp" {
			return nil, linuxSandboxPayload{}, fmt.Errorf("Bubblewrap toolchain cannot replace the private /tmp directory")
		}
		for _, reserved := range slices.Concat([]string{workspace, "/proc", "/dev", "/run"}, spec.ProtectedPaths) {
			if withinLinuxRoot(canonical, reserved) || withinLinuxRoot(reserved, canonical) {
				return nil, linuxSandboxPayload{}, fmt.Errorf("Bubblewrap toolchain path overlaps protected path %q", reserved)
			}
		}
		if !slices.Contains(paths, canonical) {
			paths = append(paths, filepath.Join(canonical, "bin"), canonical)
		}
		if err := verifyLinuxReadMount(canonical, spec.ProtectedPaths); err != nil {
			return nil, linuxSandboxPayload{}, err
		}
		args = append(args, "--ro-bind", canonical, canonical)
	}
	paths = append(paths, "/usr/local/bin", "/usr/bin", "/bin", "/usr/local/sbin", "/usr/sbin", "/sbin")
	args = append(args, "--bind", workspace, workspace)
	args = append(args, maskArgs...)
	args = append(args, "--ro-bind", executable, linuxSandboxInit, "--remount-ro", "/", "--", linuxSandboxInit, HiddenSandboxMode)
	payload := linuxSandboxPayload{
		Path: command.Path, Args: command.Args, Dir: directory,
		Env: []string{
			"PATH=" + strings.Join(paths, ":"), "PWD=" + directory, "HOME=" + linuxSandboxHome,
			"TMPDIR=/tmp", "TMP=/tmp", "TEMP=/tmp", "XDG_CONFIG_HOME=" + linuxSandboxHome + "/.config",
			"XDG_CACHE_HOME=" + linuxSandboxHome + "/.cache", "XDG_DATA_HOME=" + linuxSandboxHome + "/.local/share",
		},
	}
	for _, entry := range command.Env {
		name, value, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		switch name {
		case "LANG", "LANGUAGE", "LC_ALL", "LC_CTYPE", "LC_MESSAGES", "LC_NUMERIC", "LC_TIME", "TERM":
			payload.Env = append(payload.Env, name+"="+value)
		}
	}
	if spec.ProxyURL != "" || spec.ProxySocket != "" {
		proxy, err := url.Parse(spec.ProxyURL)
		if err != nil || proxy.Scheme != "http" || proxy.Hostname() != "127.0.0.1" || proxy.Port() == "" || proxy.User == nil || !filepath.IsAbs(spec.ProxySocket) {
			return nil, linuxSandboxPayload{}, fmt.Errorf("Bubblewrap proxy requires a private host socket and an authenticated sandbox loopback URL")
		}
		port, err := strconv.Atoi(proxy.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, linuxSandboxPayload{}, fmt.Errorf("Bubblewrap proxy URL has an invalid port")
		}
		payload.ProxyPort = port
		for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
			payload.Env = append(payload.Env, name+"="+spec.ProxyURL)
		}
	}
	return args, payload, nil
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

func linuxWorkspaceMasks(workspace string, protected []string) ([]string, error) {
	protected = slices.Clone(protected)
	slices.Sort(protected)
	var args []string
	var masks []string
	for _, path := range protected {
		path = filepath.Clean(path)
		if withinLinuxRoot(path, workspace) {
			return nil, fmt.Errorf("Bubblewrap workspace is inside protected path %q", path)
		}
		if !withinLinuxRoot(workspace, path) || coveredByLinuxMask(masks, path) {
			continue
		}
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("inspect protected Bubblewrap path %q: %w", path, err)
		}
		canonical, err := filepath.EvalSymlinks(path)
		if err != nil || canonical != path {
			return nil, fmt.Errorf("protected Bubblewrap path %q must not traverse a symlink", path)
		}
		switch {
		case info.IsDir():
			args = append(args, "--tmpfs", path, "--remount-ro", path)
		case info.Mode().IsRegular():
			args = append(args, "--ro-bind", "/dev/null", path)
		default:
			return nil, fmt.Errorf("protected Bubblewrap path %q is not a regular file or directory", path)
		}
		masks = append(masks, path)
	}
	if err := verifyLinuxMountBoundaries(workspace, masks, false); err != nil {
		return nil, err
	}
	if err := verifyLinuxWorkspaceInputs(workspace, masks); err != nil {
		return nil, err
	}
	// A masked mountpoint cannot be replaced, but a writable ancestor could
	// still be renamed. Self-bind each ancestor to pin its directory entry
	// while preserving regular writes beneath it.
	var pins []string
	for _, path := range masks {
		for ancestor := filepath.Dir(path); ancestor != workspace; ancestor = filepath.Dir(ancestor) {
			if !slices.Contains(pins, ancestor) {
				pins = append(pins, ancestor)
			}
		}
	}
	slices.Sort(pins)
	var mounts []string
	for _, path := range pins {
		mounts = append(mounts, "--bind", path, path)
	}
	return append(mounts, args...), nil
}

func coveredByLinuxMask(masks []string, path string) bool {
	return slices.ContainsFunc(masks, func(root string) bool { return withinLinuxRoot(root, path) })
}

func verifyLinuxWorkspaceInputs(workspace string, masks []string) error {
	type inode struct{ device, number uint64 }
	type linkCount struct {
		path  string
		seen  uint64
		total uint64
	}
	links := map[inode]linkCount{}
	err := filepath.WalkDir(workspace, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if coveredByLinuxMask(masks, path) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		switch {
		case entry.IsDir(), entry.Type()&os.ModeSymlink != 0:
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
		return fmt.Errorf("check Bubblewrap workspace inputs: %w", err)
	}
	for _, count := range links {
		if count.seen != count.total {
			return fmt.Errorf("Bubblewrap workspace file %q has a hard link outside the visible workspace", count.path)
		}
	}
	return nil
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
	return verifyLinuxMountBoundaries(canonical, nil, true)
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

func verifyLinuxMountBoundaries(root string, masks []string, rejectAlias bool) error {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return fmt.Errorf("inspect Bubblewrap filesystem mount boundaries: %w", err)
	}
	unescape := strings.NewReplacer("\\040", " ", "\\011", "\t", "\\012", "\n", "\\134", "\\")
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		path := unescape.Replace(fields[4])
		if path == root {
			if rejectAlias && fields[3] != "/" {
				return fmt.Errorf("Bubblewrap read-only mount %q is a host bind alias", root)
			}
		} else if withinLinuxRoot(root, path) && !coveredByLinuxMask(masks, path) {
			return fmt.Errorf("Bubblewrap filesystem projection %q contains a host mount at %q", root, path)
		}
	}
	return nil
}

// Bubblewrap reads a classic BPF program from fd 8. Restrict sockets to
// isolated IP families and prevent access to the trusted namespace init's
// private descriptors. Refuse ABIs that would reinterpret syscall numbers.
func linuxSandboxFilter() (*os.File, error) {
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
		unix.SockFilter{Code: jumpEqual, Jf: 4, K: unix.SYS_SOCKET},
		unix.SockFilter{Code: loadWord, K: 16},
		unix.SockFilter{Code: jumpEqual, Jt: 2, K: unix.AF_INET},
		unix.SockFilter{Code: jumpEqual, Jt: 1, K: unix.AF_INET6},
		unix.SockFilter{Code: ret, K: deny},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW},
	)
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
