package opencode

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"kingdom/internal/commandsandbox"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/processguardian"
	"kingdom/internal/shelltools"
)

type commandSandboxConfig struct {
	runtimeRoot string
	// toolchains are the operator's configured extra folders.
	toolchains []string
	// tools come from Kingdom's own PATH, read with home as the host home.
	tools               shelltools.Tools
	home                string
	protectedPaths      []string
	trustedServicePaths []string
}

func newCommandSandboxConfig(toolchains, protectedPaths []string) (commandSandboxConfig, error) {
	cfg := commandSandboxConfig{}
	for _, path := range protectedPaths {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return cfg, fmt.Errorf("resolve protected shell path: %w", err)
		}
		cfg.protectedPaths = append(cfg.protectedPaths, absolute)
		resolved, err := resolveSandboxPath(absolute)
		if err != nil {
			return cfg, fmt.Errorf("resolve protected shell path: %w", err)
		}
		if resolved != absolute {
			cfg.protectedPaths = append(cfg.protectedPaths, resolved)
		}
	}
	for _, path := range toolchains {
		if !filepath.IsAbs(path) {
			return cfg, fmt.Errorf("shell toolchain directory must be absolute: %q", path)
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return cfg, fmt.Errorf("resolve shell toolchain directory: %w", err)
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.IsDir() || filepath.Dir(resolved) == resolved || strings.ContainsRune(resolved, os.PathListSeparator) {
			return cfg, fmt.Errorf("invalid shell toolchain directory: %q", resolved)
		}
		for _, protected := range cfg.protectedPaths {
			overlaps, err := sandboxPathsOverlap(resolved, protected)
			if err != nil {
				return cfg, fmt.Errorf("check protected toolchain paths: %w", err)
			}
			if overlaps {
				return cfg, fmt.Errorf("shell toolchain overlaps a protected path: %q", resolved)
			}
		}
		if !slices.Contains(cfg.toolchains, resolved) {
			cfg.toolchains = append(cfg.toolchains, resolved)
		}
	}
	return cfg, nil
}

// shellAccess is what one command may read and search for programs: the
// configured folders first, then the folders from Kingdom's PATH in order. A
// discovered folder that overlaps this command's workspace, or was removed
// since Kingdom started, is left out for this command with the PATH entries
// inside it.
func (cfg commandSandboxConfig) shellAccess(workspace string) (roots, path, hidden []string, err error) {
	for _, toolchain := range cfg.toolchains {
		overlaps, err := sandboxPathsOverlap(workspace, toolchain)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("check shell workspace and toolchain: %w", err)
		}
		if overlaps {
			return nil, nil, nil, fmt.Errorf("shell toolchain overlaps the command workspace: %q", toolchain)
		}
		roots = append(roots, toolchain)
		path = append(path, filepath.Join(toolchain, "bin"), toolchain)
	}
	var dropped, kept []string
	for _, root := range cfg.tools.Roots {
		overlaps, err := sandboxPathsOverlap(workspace, root)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("check shell workspace and PATH folder: %w", err)
		}
		if info, err := os.Stat(root); overlaps || err != nil || !info.IsDir() {
			dropped = append(dropped, root)
			continue
		}
		kept = append(kept, root)
	}
	roots = append(roots, kept...)
	for _, folder := range cfg.tools.Path {
		if slices.Contains(path, folder) || pathWithin(workspace, folder) ||
			slices.ContainsFunc(dropped, func(root string) bool { return pathWithin(root, folder) }) {
			continue
		}
		path = append(path, folder)
	}
	for _, folder := range cfg.tools.Hidden {
		if slices.ContainsFunc(kept, func(root string) bool { return pathWithin(root, folder) }) {
			hidden = append(hidden, folder)
		}
	}
	return roots, path, hidden, nil
}

type commandSandbox struct {
	spec        processguardian.SandboxSpec
	broker      *commandsandbox.Broker
	runtimeRoot string
}

// prepare sets up one command's sandbox in the request's scratch and the
// run's home, which the request holds and releases.
func (cfg commandSandboxConfig) prepare(ctx context.Context, workspace, directory string, claim providerrequest.CommandClaim, scratch, home string) (*commandSandbox, error) {
	root, err := resolveCommandDirectory(workspace, ".")
	if err != nil {
		return nil, err
	}
	for _, path := range cfg.trustedServicePaths {
		overlaps, err := sandboxPathsOverlap(root, path)
		if err != nil {
			return nil, fmt.Errorf("check trusted shell paths: %w", err)
		}
		if overlaps {
			return nil, fmt.Errorf("shell workspace overlaps a trusted Kingdom or OpenCode path: %q", path)
		}
	}
	roots, path, hidden, err := cfg.shellAccess(root)
	if err != nil {
		return nil, err
	}
	protected, err := sandboxProtectedPaths(ctx, root, cfg.protectedPaths)
	if err != nil {
		return nil, err
	}
	relative, err := filepath.Rel(root, directory)
	if err != nil {
		return nil, fmt.Errorf("check shell working directory: %w", err)
	}
	for part := range strings.SplitSeq(relative, string(filepath.Separator)) {
		if slices.Contains(shellReservedNames, strings.ToLower(part)) {
			return nil, fmt.Errorf("command working directory is reserved")
		}
	}
	for _, path := range protected {
		if pathWithin(path, directory) {
			return nil, fmt.Errorf("command working directory is reserved")
		}
	}
	var configuredProtected []string
	for _, path := range cfg.protectedPaths {
		if pathWithin(root, path) {
			configuredProtected = append(configuredProtected, path)
		}
	}
	for _, private := range []string{scratch, home} {
		if private == "" || pathWithin(root, private) || pathWithin(private, root) {
			return nil, fmt.Errorf("shell scratch and home directories must be outside the workspace")
		}
	}
	sandbox := &commandSandbox{runtimeRoot: cfg.runtimeRoot, spec: processguardian.SandboxSpec{
		Workspace: root, ScratchDir: scratch, HomeDir: home, TrackScratch: true,
		ProtectedPaths: protected, ConfiguredProtectedPaths: configuredProtected, ToolchainRoots: roots, Path: path, HiddenPaths: hidden,
	}}
	if runtime.GOOS == "linux" {
		sandbox.spec.ReservedNames = shellReservedNames
	}
	if len(claim.Network.AllowedDomains) == 0 {
		return sandbox, nil
	}
	options := commandsandbox.Options{
		AllowedHosts: claim.Network.AllowedDomains, DeniedCIDRs: claim.Network.DeniedCIDRs,
	}
	if runtime.GOOS == "linux" {
		// Unix socket names are bounded independently of the workspace path.
		options.SocketDir = "/tmp"
	}
	sandbox.broker, err = commandsandbox.NewBroker(ctx, options)
	if err != nil {
		sandbox.close(processguardian.Result{Quiescent: true})
		return nil, fmt.Errorf("start shell HTTPS broker: %w", err)
	}
	sandbox.spec.ProxyURL, sandbox.spec.ProxySocket = sandbox.broker.ProxyURL, sandbox.broker.SocketPath
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		sandbox.spec.BrokerReservation, sandbox.spec.BrokerPortHold, err = sandbox.broker.DuplicateReservation()
		if err != nil {
			sandbox.close(processguardian.Result{Quiescent: true})
			return nil, fmt.Errorf("reserve shell HTTPS broker endpoint: %w", err)
		}
	}
	return sandbox, nil
}

func (s *commandSandbox) close(result processguardian.Result) {
	if s.broker != nil {
		_ = s.broker.Close()
	}
	if s.spec.BrokerReservation != nil {
		reservation := []*os.File{s.spec.BrokerReservation}
		if s.spec.BrokerPortHold != nil {
			reservation = append(reservation, s.spec.BrokerPortHold)
		}
		if result.Quiescent || result.ChildPID == 0 {
			closeReservation(reservation)
		} else {
			// Keep the port reserved if the guardian exits while the shell
			// could still hold its native network permission.
			go func(owner processguardian.Ownership) {
				ticker := time.NewTicker(250 * time.Millisecond)
				defer ticker.Stop()
				for !processguardian.ManagedProcessAbsent(owner.ChildPID, owner.TreeID, owner.ChildIdentityToken, owner.TreeIdentityToken) {
					<-ticker.C
				}
				closeReservation(reservation)
			}(result.Ownership)
		}
	}
	// The request releases the directory; a proven stopped command only
	// releases its own hold on it.
	if result.Quiescent && result.GuardID != "" {
		_ = processguardian.ReleaseCommandScratch(context.Background(), s.runtimeRoot, result.GuardID)
	}
}

func closeReservation(files []*os.File) {
	for _, file := range files {
		_ = file.Close()
	}
}

func pathWithin(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

// Resolve the existing part of an operator path even if the file or directory
// has yet to be created.
func resolveSandboxPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !os.IsNotExist(err) {
		return resolved, err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", err
	}
	resolved, err = resolveSandboxPath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(path)), nil
}

func sandboxPathsOverlap(first, second string) (bool, error) {
	if pathWithin(first, second) || pathWithin(second, first) {
		return true, nil
	}
	// Lexical comparison cannot recognize alternate spellings on volumes that
	// are case insensitive. Compare the actual objects in both ancestor chains.
	for _, pair := range [][2]string{{first, second}, {second, first}} {
		root, err := os.Stat(pair[0])
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		path, err := resolveSandboxPath(pair[1])
		if err != nil {
			return false, err
		}
		for {
			info, err := os.Stat(path)
			if err != nil && !os.IsNotExist(err) {
				return false, err
			}
			if info != nil && os.SameFile(root, info) {
				return true, nil
			}
			parent := filepath.Dir(path)
			if path == parent {
				break
			}
			path = parent
		}
	}
	return false, nil
}

var shellReservedNames = []string{".git", ".kingdom", ".opencode", "opencode.json", "opencode.jsonc"}

func sandboxProtectedPaths(ctx context.Context, workspace string, configured []string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	protected := make([]string, 0, len(shellReservedNames)+len(configured))
	for _, name := range shellReservedNames {
		protected = append(protected, filepath.Join(workspace, name))
	}
	for _, path := range configured {
		if path == workspace {
			return nil, fmt.Errorf("command workspace is a protected path")
		}
		// A prepared workspace can live in the Kingdom state directory. The
		// sandbox grants its exact subtree while excluding the other state.
		if !pathWithin(path, workspace) {
			protected = append(protected, path)
		}
	}
	if runtime.GOOS == "linux" {
		// Nested exclusions and inode checks must use the same pinned tree
		// the guardian projects into Bubblewrap.
		slices.Sort(protected)
		return slices.Compact(protected), nil
	}
	err := filepath.WalkDir(workspace, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == workspace {
			return nil
		}
		if slices.Contains(shellReservedNames, strings.ToLower(entry.Name())) || slices.Contains(protected, path) {
			protected = append(protected, path)
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type().IsRegular() {
			return checkSandboxFileLinks(path, entry)
		}
		if !entry.IsDir() && !entry.Type().IsRegular() && entry.Type()&os.ModeSymlink == 0 {
			return fmt.Errorf("workspace contains a special file %q", path)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("inspect protected shell workspace paths: %w", err)
	}
	slices.Sort(protected)
	return slices.Compact(protected), nil
}

// discoverShellTools reads the PATH Kingdom started with and logs the
// folders it leaves out. Windows uses only
// the configured toolchain folders: its installs have no bin layout to follow.
func discoverShellTools(inherited, protected []string) (shelltools.Tools, string) {
	if runtime.GOOS == "windows" {
		return shelltools.Tools{}, ""
	}
	// The real home guards its folders even when HOME is unset.
	home := serviceEnvValue(inherited, "HOME")
	if account, err := user.Current(); home == "" && err == nil {
		home = account.HomeDir
	}
	tools := shelltools.Discover(shelltools.Options{
		PathList:  serviceEnvValue(inherited, "PATH"),
		System:    processguardian.SystemPath(),
		Home:      home,
		Protected: protected,
		Check:     processguardian.CheckToolchainRoot,
	})
	for _, folder := range tools.Folders {
		if folder.Status == shelltools.LeftOut {
			slog.Info("shell PATH folder left out", "folder", folder.Entry, "reason", folder.Reason)
		}
	}
	if home != "" {
		home = filepath.Clean(home)
	}
	return tools, home
}
