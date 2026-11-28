package opencode

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"kingdom/internal/commandsandbox"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/processguardian"
	"kingdom/internal/securefs"
)

type commandSandboxConfig struct {
	toolchains          []string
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

type commandSandbox struct {
	spec   processguardian.SandboxSpec
	broker *commandsandbox.Broker
}

func (cfg commandSandboxConfig) prepare(ctx context.Context, workspace, directory string, claim providerrequest.CommandClaim) (*commandSandbox, error) {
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
	for _, toolchain := range cfg.toolchains {
		overlaps, err := sandboxPathsOverlap(root, toolchain)
		if err != nil {
			return nil, fmt.Errorf("check shell workspace and toolchain: %w", err)
		}
		if overlaps {
			return nil, fmt.Errorf("shell toolchain overlaps the command workspace: %q", toolchain)
		}
	}
	protected, err := sandboxProtectedPaths(ctx, root, cfg.protectedPaths)
	if err != nil {
		return nil, err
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
	scratch, err := os.MkdirTemp("", "kingdom-shell-")
	if err != nil {
		return nil, fmt.Errorf("create private shell scratch directory: %w", err)
	}
	resolvedScratch, err := filepath.EvalSymlinks(scratch)
	if err != nil || pathWithin(root, resolvedScratch) {
		_ = os.Remove(scratch)
		return nil, fmt.Errorf("private shell scratch directory must be outside the workspace")
	}
	if err := securefs.ProtectCurrentUserOnlyPath(resolvedScratch); err != nil {
		_ = os.Remove(scratch)
		return nil, fmt.Errorf("protect private shell scratch directory: %w", err)
	}
	sandbox := &commandSandbox{spec: processguardian.SandboxSpec{
		Workspace: root, ScratchDir: resolvedScratch,
		ProtectedPaths: protected, ConfiguredProtectedPaths: configuredProtected, ToolchainRoots: cfg.toolchains,
	}}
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
		sandbox.spec.BrokerReservation, err = sandbox.broker.DuplicateTCPListener()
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
		if result.Quiescent || result.ChildPID == 0 {
			_ = s.spec.BrokerReservation.Close()
		} else {
			// Keep the address reserved if the guardian exits while the shell
			// could still hold its native network permission.
			go func(reservation *os.File, owner processguardian.Ownership) {
				ticker := time.NewTicker(250 * time.Millisecond)
				defer ticker.Stop()
				for !processguardian.ManagedProcessAbsent(owner.ChildPID, owner.TreeID, owner.ChildIdentityToken, owner.TreeIdentityToken) {
					<-ticker.C
				}
				_ = reservation.Close()
			}(s.spec.BrokerReservation, result.Ownership)
		}
	}
	if result.Quiescent {
		_ = os.RemoveAll(s.spec.ScratchDir)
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
		if runtime.GOOS != "linux" && entry.Type().IsRegular() {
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

// commandEnvironment gives the shell a small environment independent of the
// service's model credentials, proxy settings and user startup configuration.
func commandEnvironment(inherited, toolchains []string) []string {
	env := make([]string, 0, 10)
	path := make([]string, 0, 2*len(toolchains)+4)
	for _, root := range toolchains {
		path = append(path, filepath.Join(root, "bin"), root)
	}
	if runtime.GOOS == "windows" {
		systemRoot := os.Getenv("SystemRoot")
		if !filepath.IsAbs(systemRoot) {
			systemRoot = `C:\Windows`
		}
		system32 := filepath.Join(systemRoot, "System32")
		path = append(path, system32, systemRoot, filepath.Join(system32, "Wbem"))
		env = append(env, "SystemRoot="+systemRoot, "ComSpec="+filepath.Join(system32, "cmd.exe"), "PATHEXT=.COM;.EXE;.BAT;.CMD")
	} else {
		path = append(path, "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	}
	env = append(env, "PATH="+strings.Join(path, string(os.PathListSeparator)))
	for _, entry := range inherited {
		name, _, _ := strings.Cut(entry, "=")
		switch name {
		case "LANG", "LC_ALL", "LC_CTYPE", "LC_MESSAGES", "LC_NUMERIC", "LC_TIME":
			env = append(env, entry)
		}
	}
	return env
}
