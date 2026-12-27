package guardedshell

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"kingdom/internal/commandsandbox"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/execution/workspacepaths"
	"kingdom/internal/javaagent"
	"kingdom/internal/processguardian"
	"kingdom/internal/shelltools"
)

type SandboxConfig struct {
	RuntimeRoot string
	// toolchains are the operator's configured extra folders.
	toolchains []string
	// tools come from Kingdom's own PATH, read with home as the host home;
	// languages are the toolchains their programs find outside PATH.
	tools               shelltools.Tools
	languages           []shelltools.Toolchain
	home                string
	protectedPaths      []string
	TrustedServicePaths []string
}

func NewSandboxConfig(toolchains, protectedPaths []string) (SandboxConfig, error) {
	cfg := SandboxConfig{}
	for _, path := range protectedPaths {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return cfg, fmt.Errorf("resolve protected shell path: %w", err)
		}
		cfg.protectedPaths = append(cfg.protectedPaths, absolute)
		resolved, err := ResolveSandboxPath(absolute)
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
			overlaps, err := SandboxPathsOverlap(resolved, protected)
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

// shellAccess is what one command may read and run: roots it may read, the
// PATH folders it searches, folders inside roots it may not read, and the
// variables that name its toolchains.
type shellAccess struct {
	roots, path, hidden, env []string
	// javaAgent points the command's JVMs at its proxy, if it has one.
	javaAgent string
}

// shellAccess grants the configured folders first, then the folders from
// Kingdom's PATH in order, then the toolchains found outside PATH. A
// discovered folder that overlaps this command's workspace, or was removed
// since Kingdom started, is left out for this command, with the PATH entries
// inside it and a toolchain's variables.
func (cfg SandboxConfig) shellAccess(workspace string) (shellAccess, error) {
	var access shellAccess
	for _, toolchain := range cfg.toolchains {
		overlaps, err := SandboxPathsOverlap(workspace, toolchain)
		if err != nil {
			return shellAccess{}, fmt.Errorf("check shell workspace and toolchain: %w", err)
		}
		if overlaps {
			return shellAccess{}, fmt.Errorf("shell toolchain overlaps the command workspace: %q", toolchain)
		}
		access.roots = append(access.roots, toolchain)
		access.path = append(access.path, filepath.Join(toolchain, "bin"), toolchain)
	}
	usable := func(root string) (bool, error) {
		overlaps, err := SandboxPathsOverlap(workspace, root)
		if err != nil {
			return false, fmt.Errorf("check shell workspace and tool folder: %w", err)
		}
		info, err := os.Stat(root)
		return !overlaps && err == nil && info.IsDir(), nil
	}
	var dropped, kept []string
	for _, root := range cfg.tools.Roots {
		ok, err := usable(root)
		if err != nil {
			return shellAccess{}, err
		}
		if !ok {
			dropped = append(dropped, root)
			continue
		}
		kept = append(kept, root)
	}
	access.roots = append(access.roots, kept...)
	for _, folder := range cfg.tools.Path {
		if slices.Contains(access.path, folder) || pathWithin(workspace, folder) ||
			slices.ContainsFunc(dropped, func(root string) bool { return pathWithin(root, folder) }) {
			continue
		}
		access.path = append(access.path, folder)
	}
	for _, folder := range cfg.tools.Hidden {
		if slices.ContainsFunc(kept, func(root string) bool { return pathWithin(root, folder) }) {
			access.hidden = append(access.hidden, folder)
		}
	}
	for _, language := range cfg.languages {
		all := len(language.Roots) > 0
		for _, root := range language.Roots {
			ok, err := usable(root)
			if err != nil {
				return shellAccess{}, err
			}
			all = all && ok
		}
		if !all {
			continue
		}
		access.roots = append(access.roots, language.Roots...)
		access.env = append(access.env, language.Env...)
		// A JVM whose agent jar is gone doesn't start, so a jar removed
		// since Kingdom started is left out.
		if info, err := os.Stat(language.Agent); language.Agent != "" && err == nil && info.Mode().IsRegular() {
			access.javaAgent = language.Agent
		}
	}
	return access, nil
}

// SeedRunHome gives a new run's home what its toolchains need there, such
// as links to rustup's installed toolchains, before any command runs.
func (cfg SandboxConfig) SeedRunHome(home string) error {
	for _, language := range cfg.languages {
		for _, entry := range language.Seed {
			path := filepath.Join(home, entry.Path)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return fmt.Errorf("Prepare %s in the run home: %w", language.Name, err)
			}
			if entry.Link != "" {
				if err := os.Symlink(entry.Link, path); err != nil {
					return fmt.Errorf("Prepare %s in the run home: %w", language.Name, err)
				}
				continue
			}
			if err := os.WriteFile(path, entry.Content, 0o600); err != nil {
				return fmt.Errorf("Prepare %s in the run home: %w", language.Name, err)
			}
		}
	}
	return nil
}

type Sandbox struct {
	Spec        processguardian.SandboxSpec
	broker      *commandsandbox.Broker
	RuntimeRoot string
	// mavenSettings is this command's Maven proxy settings file.
	mavenSettings string
}

// Prepare sets up one command's sandbox in the request's scratch and the
// run's home, which the request holds and releases.
func (cfg SandboxConfig) Prepare(ctx context.Context, workspace, directory string, claim providerrequest.CommandClaim, scratch, home string) (*Sandbox, error) {
	root, err := workspacepaths.Directory(workspace, ".")
	if err != nil {
		return nil, err
	}
	for _, path := range cfg.TrustedServicePaths {
		overlaps, err := SandboxPathsOverlap(root, path)
		if err != nil {
			return nil, fmt.Errorf("check trusted shell paths: %w", err)
		}
		if overlaps {
			return nil, fmt.Errorf("shell workspace overlaps a trusted Kingdom or OpenCode path: %q", path)
		}
	}
	access, err := cfg.shellAccess(root)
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
		if workspacepaths.Within(path, directory) {
			return nil, fmt.Errorf("command working directory is reserved")
		}
	}
	var configuredProtected []string
	for _, path := range cfg.protectedPaths {
		if workspacepaths.Within(root, path) {
			configuredProtected = append(configuredProtected, path)
		}
	}
	for _, private := range []string{scratch, home} {
		if private == "" || pathWithin(root, private) || pathWithin(private, root) {
			return nil, fmt.Errorf("shell scratch and home directories must be outside the workspace")
		}
	}
	sandbox := &Sandbox{RuntimeRoot: cfg.RuntimeRoot, Spec: processguardian.SandboxSpec{
		Workspace: root, ScratchDir: scratch, HomeDir: home, TrackScratch: true,
		ProtectedPaths: protected, ConfiguredProtectedPaths: configuredProtected, ToolchainRoots: access.roots, Path: access.path, HiddenPaths: access.hidden, Environment: access.env,
	}}
	if runtime.GOOS == "linux" {
		sandbox.Spec.ReservedNames = shellReservedNames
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
		sandbox.Close(processguardian.Result{Quiescent: true})
		return nil, fmt.Errorf("start shell HTTPS broker: %w", err)
	}
	sandbox.Spec.ProxyURL, sandbox.Spec.ProxySocket = sandbox.broker.ProxyURL, sandbox.broker.SocketPath
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		sandbox.Spec.BrokerReservation, sandbox.Spec.BrokerPortHold, err = sandbox.broker.DuplicateReservation()
		if err != nil {
			sandbox.Close(processguardian.Result{Quiescent: true})
			return nil, fmt.Errorf("reserve shell HTTPS broker endpoint: %w", err)
		}
	}
	if access.javaAgent != "" {
		if err := sandbox.addJVMProxy(access.javaAgent, scratch); err != nil {
			sandbox.Close(processguardian.Result{Quiescent: true})
			return nil, err
		}
	}
	return sandbox, nil
}

// addJVMProxy points the command's JVMs at its proxy, which they can't read
// from HTTPS_PROXY: the agent serves Java's own HTTP client and Gradle, and a
// global settings file serves Maven, which reads proxies only from settings.
// The file names the credential through variables, so it holds no secret.
func (s *Sandbox) addJVMProxy(agent, scratch string) error {
	endpoint, err := url.Parse(s.Spec.ProxyURL)
	if err != nil || endpoint.User == nil {
		return errors.New("read the shell HTTPS broker endpoint")
	}
	password, _ := endpoint.User.Password()
	settings, err := os.CreateTemp(scratch, "maven-proxy-*.xml")
	if err != nil {
		return fmt.Errorf("create Maven proxy settings: %w", err)
	}
	s.mavenSettings = settings.Name()
	_, err = fmt.Fprintf(settings, mavenProxySettings, endpoint.Hostname(), endpoint.Port())
	if closeErr := settings.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write Maven proxy settings: %w", err)
	}
	s.Spec.Environment = append(s.Spec.Environment,
		"JAVA_TOOL_OPTIONS="+processguardian.JavaAgentOptions(agent),
		"MAVEN_ARGS="+processguardian.MavenSettingsArguments(scratch, filepath.Base(settings.Name())),
		"KINGDOM_PROXY_USER="+endpoint.User.Username(), "KINGDOM_PROXY_PASSWORD="+password)
	return nil
}

// mavenProxySettings takes the proxy's host and port. Maven reads <port> as
// a number before it expands variables, so only the credential is one.
const mavenProxySettings = `<settings>
  <proxies>
    <proxy>
      <id>kingdom</id>
      <protocol>https</protocol>
      <host>%s</host>
      <port>%s</port>
      <username>${env.KINGDOM_PROXY_USER}</username>
      <password>${env.KINGDOM_PROXY_PASSWORD}</password>
    </proxy>
  </proxies>
</settings>
`

func (s *Sandbox) Close(result processguardian.Result) {
	if s.mavenSettings != "" {
		_ = os.Remove(s.mavenSettings)
	}
	if s.broker != nil {
		_ = s.broker.Close()
	}
	if s.Spec.BrokerReservation != nil {
		reservation := []*os.File{s.Spec.BrokerReservation}
		if s.Spec.BrokerPortHold != nil {
			reservation = append(reservation, s.Spec.BrokerPortHold)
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
		_ = processguardian.ReleaseCommandScratch(context.Background(), s.RuntimeRoot, result.GuardID)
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
func ResolveSandboxPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !os.IsNotExist(err) {
		return resolved, err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", err
	}
	resolved, err = ResolveSandboxPath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(path)), nil
}

func SandboxPathsOverlap(first, second string) (bool, error) {
	if workspacepaths.Within(first, second) || workspacepaths.Within(second, first) {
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
		path, err := ResolveSandboxPath(pair[1])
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
		if !workspacepaths.Within(path, workspace) {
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

// buildJavaAgent builds, once per agent source, the agent that points a
// command's JVMs at its proxy, with the JDK that commands share.
func buildJavaAgent(jdk string, protected []string) (string, error) {
	directory, err := javaagent.Directory()
	if err != nil {
		return "", err
	}
	jar, err := javaagent.Build(context.Background(), jdk, directory)
	if err != nil {
		return "", err
	}
	// The jar is named by its real folder, which commands are granted like
	// any toolchain folder.
	directory = filepath.Dir(jar)
	for _, path := range protected {
		if pathWithin(path, directory) || pathWithin(directory, path) {
			return "", fmt.Errorf("the Java agent folder %q overlaps protected path %q", directory, path)
		}
	}
	if err := processguardian.CheckToolchainRoot(directory); err != nil {
		return "", fmt.Errorf("the Java agent folder %q can't be shared: %w", directory, err)
	}
	return jar, nil
}

// discoverShellTools reads the PATH Kingdom started with and the toolchains
// its programs find outside PATH, and logs what is left out. Windows shells
// get only the configured folders.
func DiscoverShellTools(inherited, protected []string) (shelltools.Tools, []shelltools.Toolchain, string) {
	if runtime.GOOS == "windows" {
		return shelltools.Tools{}, nil, ""
	}
	// The real home guards its folders even when HOME is unset.
	home := environmentValue(inherited, "HOME")
	if account, err := user.Current(); home == "" && err == nil {
		home = account.HomeDir
	}
	opts := shelltools.Options{
		PathList:  environmentValue(inherited, "PATH"),
		System:    processguardian.SystemPath(),
		Home:      home,
		Protected: protected,
		Check:     processguardian.CheckToolchainRoot,
	}
	tools := shelltools.Discover(opts)
	for _, folder := range tools.Folders {
		if folder.Status == shelltools.LeftOut {
			slog.Info("shell PATH folder left out", "folder", folder.Entry, "reason", folder.Reason)
		}
	}
	languages := shelltools.DiscoverToolchains(opts, func(name string) string { return environmentValue(inherited, name) })
	for i := range languages {
		if languages[i].Name == shelltools.Java && languages[i].Status == shelltools.Available {
			jar, err := buildJavaAgent(languages[i].Roots[0], protected)
			if err != nil {
				slog.Warn("Java programs in shells can't download", "error", err)
			}
			languages[i].AddJavaAgent(jar, err)
		}
	}
	for _, language := range languages {
		if language.Status == shelltools.LeftOut {
			slog.Info("shell toolchain left out", "toolchain", language.Name, "folder", language.Path, "reason", language.Reason)
		}
	}
	if home != "" {
		home = filepath.Clean(home)
	}
	return tools, languages, home
}

// SetDiscoveredTools adds the host tool inventory for adapters that discover it.
func (cfg *SandboxConfig) SetDiscoveredTools(tools shelltools.Tools, languages []shelltools.Toolchain) {
	cfg.tools = tools
	cfg.languages = languages
}

func (cfg SandboxConfig) ToolchainRoots() []string {
	return slices.Clone(cfg.toolchains)
}

func (cfg SandboxConfig) CheckRunHomes(root string) error {
	for _, protected := range cfg.protectedPaths {
		if overlaps, err := SandboxPathsOverlap(root, protected); err != nil || overlaps {
			return fmt.Errorf("the folder of runs' shell homes %q overlaps protected path %q", root, protected)
		}
	}
	return nil
}

func environmentValue(env []string, name string) string {
	for i := len(env) - 1; i >= 0; i-- {
		key, value, ok := strings.Cut(env[i], "=")
		if ok && (key == name || (runtime.GOOS == "windows" && strings.EqualFold(key, name))) {
			return value
		}
	}
	return ""
}
