//go:build windows

package processguardian

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unsafe"

	flatbuffers "github.com/google/flatbuffers/go"
	"golang.org/x/sys/windows"

	"kingdom/internal/commandsandbox"
	"kingdom/internal/securefs"
)

// This is the native ProcessContainer interface described in the Microsoft MXC
// v1.1.0 sources (MIT), external/windows-sdk/ProcessSecurityEnvironment.fbs and
// src/mxc-sdk/src/backends/process_container/common/secenv.rs. Attaching PSEC
// directly lets Kingdom keep ownership of the actual suspended process and job.
const (
	psecFilesystemDeny                     = 0x0001
	psecNetworkProxy                       = 0x0002
	psecNetworkIngress                     = 0x0008
	psecTerminateOnClose                   = 0x0001
	procThreadAttributeSecurityEnvironment = 0x00020023
	procThreadAttributeJobList             = 0x0002000D
	tokenIsAppContainer                    = windows.TokenLogonSid + 1
)

var (
	processModelDLL         = windows.NewLazySystemDLL("processmodel.dll")
	psecCreate              = processModelDLL.NewProc("CreateProcessSecurityEnvironment")
	psecClose               = processModelDLL.NewProc("CloseProcessSecurityEnvironment")
	psecQuerySupport        = processModelDLL.NewProc("QueryProcessSecurityEnvironmentSupport")
	psecSupportsVersion     = processModelDLL.NewProc("IsProcessSecurityEnvironmentVersionSupported")
	getCurrentPackageFamily = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetCurrentPackageFamilyName")
	isProcessInJob          = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")
)

func checkWindowsSandboxHost(proxy bool) error {
	for _, proc := range []*windows.LazyProc{psecCreate, psecClose, psecQuerySupport, psecSupportsVersion} {
		if err := proc.Find(); err != nil {
			return fmt.Errorf("Windows ProcessContainer requires a serviced Windows 11 build with PSEC: %w", err)
		}
	}
	var available uint8
	var minor uint32
	result, _, _ := psecSupportsVersion.Call(1, uintptr(unsafe.Pointer(&available)), uintptr(unsafe.Pointer(&minor)))
	if int32(result) < 0 || available == 0 || minor < 1 {
		return fmt.Errorf("Windows ProcessContainer requires PSEC 1.1 (HRESULT 0x%08x)", uint32(result))
	}
	var features uint64
	result, _, _ = psecQuerySupport.Call(uintptr(unsafe.Pointer(&features)))
	if int32(result) < 0 || features&(psecFilesystemDeny|psecNetworkIngress) != psecFilesystemDeny|psecNetworkIngress {
		return fmt.Errorf("Windows ProcessContainer requires native filesystem denial and ingress controls (HRESULT 0x%08x)", uint32(result))
	}
	if proxy && features&psecNetworkProxy == 0 {
		return errors.New("Windows ProcessContainer requires native proxy enforcement for approved HTTPS destinations")
	}
	return nil
}

func probeSandbox(ctx context.Context, executable string) error {
	return runWindowsSandboxProbeHelper(ctx, executable, "probe")
}

func probeSandboxProxy(ctx context.Context, executable string) error {
	return runWindowsSandboxProbeHelper(ctx, executable, "probe-proxy")
}

func runWindowsSandboxProbeHelper(ctx context.Context, executable, mode string) error {
	command := exec.CommandContext(ctx, executable, HiddenSandboxMode, mode)
	command.Dir = filepath.Dir(executable)
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("Windows ProcessContainer probe failed: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func dispatchSandboxHelper(args []string) int {
	if len(args) != 1 || (args[0] != "probe" && args[0] != "probe-proxy") {
		fmt.Fprintln(os.Stderr, "invalid Windows sandbox helper request")
		return 1
	}
	if err := runWindowsSandboxProbe(args[0] == "probe-proxy"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func runWindowsSandboxProbe(useProxy bool) error {
	if err := checkWindowsSandboxHost(useProxy); err != nil {
		return err
	}
	var proxyURL string
	if useProxy {
		if _, err := windowsSandboxPackageFamily(); err != nil {
			return err
		}
		endpoint, closeProxy, err := startWindowsSandboxProxyProbe()
		if err != nil {
			return err
		}
		defer closeProxy()
		proxyURL = endpoint
	}
	root, err := os.MkdirTemp("", "kingdom-psec-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	workspace, scratch, protected := filepath.Join(root, "workspace"), filepath.Join(root, "scratch"), filepath.Join(root, "workspace", "protected")
	for _, path := range []string{workspace, scratch, protected} {
		if err := os.Mkdir(path, 0o700); err != nil {
			return err
		}
	}
	if err := securefs.ProtectCurrentUserOnlyPath(scratch); err != nil {
		return fmt.Errorf("protect PSEC scratch probe: %w", err)
	}
	for _, path := range []string{filepath.Join(protected, "marker"), filepath.Join(root, "marker")} {
		if err := os.WriteFile(path, []byte("probe"), 0o600); err != nil {
			return err
		}
		// AppContainer would otherwise be able to read this fixture. Prove the
		// explicit filesystem deny independently from the token's default ACLs.
		descriptor, err := windows.SecurityDescriptorFromString("D:(A;;FA;;;OW)(A;;GR;;;AC)")
		if err != nil {
			return err
		}
		dacl, _, err := descriptor.DACL()
		if err != nil {
			return err
		}
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
			return fmt.Errorf("create PSEC access-probe ACL: %w", err)
		}
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	canary, finishCanary, err := startWindowsSandboxLoopbackCanary()
	if err != nil {
		return err
	}
	defer finishCanary()
	input, output, err := os.Pipe()
	if err != nil {
		return err
	}
	defer closeFiles(input, output)
	job, err := createWindowsGuardianJob("")
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job)
	curl := `"` + filepath.Join(system, "curl.exe") + `"`
	probe := `type protected\marker >nul 2>&1 && exit /b 41` +
		` & type ..\marker >nul 2>&1 && exit /b 42` +
		` & (echo workspace>probe) && (echo scratch>"%TEMP%\probe") || exit /b 43` +
		` & ` + curl + ` -q --version >nul 2>&1 || exit /b 44` +
		` & ` + windowsSandboxDirectProbe(curl, canary) + ` && exit /b 45` +
		` & exit /b 0`
	command := Command{Path: filepath.Join(system, "cmd.exe"), Args: []string{"/C", probe}, Dir: workspace, Sandbox: &SandboxSpec{
		Workspace: workspace, ScratchDir: scratch, ProtectedPaths: []string{protected}, ProxyURL: proxyURL,
	}}
	process, thread, _, securityEnvironment, err := createSuspendedSandboxedCommand(command, job, input, output, output)
	if err != nil {
		return err
	}
	defer closeWindowsSecurityEnvironment(securityEnvironment)
	defer windows.CloseHandle(process)
	defer windows.CloseHandle(thread)
	defer windows.TerminateProcess(process, 1)
	if _, err := windows.ResumeThread(thread); err != nil {
		return fmt.Errorf("release PSEC probe: %w", err)
	}
	wait, err := windows.WaitForSingleObject(process, 10_000)
	if err != nil {
		return fmt.Errorf("wait for PSEC probe: %w", err)
	}
	if wait != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("unexpected PSEC probe wait result %d", wait)
	}
	var exit uint32
	if err := windows.GetExitCodeProcess(process, &exit); err != nil {
		return err
	}
	if exit != 0 {
		return fmt.Errorf("PSEC workspace access probe rejected host configuration (exit %d)", exit)
	}
	if finishCanary() {
		return errors.New("PSEC allowed a connection to an unrelated host loopback port during the probe")
	}
	return nil
}

func startWindowsSandboxProxyProbe() (string, func(), error) {
	listener, err := listenWindowsSandboxProbe()
	if err != nil {
		return "", nil, fmt.Errorf("listen for Windows sandbox HTTPS proxy probe: %w", err)
	}
	server := &http.Server{
		ReadHeaderTimeout: 3 * time.Second,
		WriteTimeout:      3 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
			if request.Method != http.MethodConnect || request.Host != "kingdom-probe.invalid:443" {
				http.Error(w, "unexpected sandbox proxy probe request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Proxy-Authenticate", `Basic realm="Kingdom shell"`)
			http.Error(w, "proxy authorization required", http.StatusProxyAuthRequired)
		}),
	}
	go func() { _ = server.Serve(listener) }()
	return "http://" + listener.Addr().String(), func() {
		_ = server.Close()
		_ = listener.Close()
	}, nil
}

func listenWindowsSandboxProbe() (net.Listener, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return commandsandbox.ListenLoopbackTCP(ctx)
}

func closeWindowsSecurityEnvironment(handle windows.Handle) {
	if handle != 0 {
		psecClose.Call(uintptr(handle))
	}
}

type windowsSandboxPolicy struct {
	writable []string
	readOnly []string
	denied   []string
	proxy    string
	peer     string
}

func windowsSandboxCommand(command Command) (Command, windowsSandboxPolicy, error) {
	var policy windowsSandboxPolicy
	spec := command.Sandbox
	workspace, err := windowsSandboxDirectory(spec.Workspace)
	if err != nil {
		return command, policy, fmt.Errorf("resolve Windows sandbox workspace: %w", err)
	}
	scratch, err := windowsSandboxDirectory(spec.ScratchDir)
	if err != nil {
		return command, policy, fmt.Errorf("resolve Windows sandbox scratch directory: %w", err)
	}
	if windowsSandboxWithin(workspace, scratch) || windowsSandboxWithin(scratch, workspace) {
		return command, policy, fmt.Errorf("Windows sandbox workspace and scratch must be separate")
	}
	directory, err := windowsSandboxDirectory(command.Dir)
	if err != nil || !windowsSandboxWithin(workspace, directory) {
		return command, policy, fmt.Errorf("Windows sandbox working directory must be inside the workspace")
	}
	command.Dir = directory
	policy.writable = []string{workspace, scratch}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return command, policy, err
	}
	if !strings.EqualFold(command.Path, filepath.Join(system, "cmd.exe")) {
		return command, policy, fmt.Errorf("Windows sandbox shell must be the system cmd.exe")
	}
	windowsRoot, err := windows.GetWindowsDirectory()
	if err != nil {
		return command, policy, err
	}
	for _, writable := range policy.writable {
		if filepath.Dir(writable) == writable || windowsSandboxWithin(writable, windowsRoot) || windowsSandboxWithin(windowsRoot, writable) {
			return command, policy, fmt.Errorf("Windows sandbox writable directories must be outside the system directory and volume roots")
		}
	}
	policy.readOnly = append(policy.readOnly, system, filepath.Join(windowsRoot, "WinSxS"))
	if path := filepath.Join(windowsRoot, "SysWOW64"); isWindowsDirectory(path) {
		policy.readOnly = append(policy.readOnly, path)
	}
	toolchains := make([]string, 0, len(spec.ToolchainRoots))
	for _, root := range spec.ToolchainRoots {
		canonical, err := windowsSandboxDirectory(root)
		if err != nil {
			return command, policy, fmt.Errorf("resolve Windows sandbox toolchain: %w", err)
		}
		policy.readOnly = append(policy.readOnly, canonical)
		toolchains = append(toolchains, canonical)
	}
	// ProcessContainer can grant access independently through application-package
	// ACLs. Explicitly deny accessible drive roots, then grant specific children.
	drives, err := windows.GetLogicalDrives()
	if err != nil {
		return command, policy, fmt.Errorf("list Windows sandbox volumes: %w", err)
	}
	if drives == 0 {
		return command, policy, fmt.Errorf("Windows sandbox volume list is empty")
	}
	for letter := range 26 {
		if drives&(1<<letter) != 0 {
			policy.denied = append(policy.denied, string(rune('A'+letter))+`:\`)
		}
	}
	for _, protected := range spec.ProtectedPaths {
		if !windowsSandboxLocal(protected) {
			return command, policy, fmt.Errorf("Windows sandbox protected paths must be absolute local paths")
		}
		for _, grant := range append(slices.Clone(policy.writable), policy.readOnly...) {
			if windowsSandboxWithin(protected, grant) {
				return command, policy, fmt.Errorf("Windows sandbox grant %q is inside protected path %q", grant, protected)
			}
		}
		policy.denied = append(policy.denied, protected)
	}
	if spec.ProxySocket != "" {
		return command, policy, fmt.Errorf("Windows sandbox requires a packaged TCP proxy")
	}
	if spec.ProxyURL != "" {
		policy.proxy, err = windowsSandboxProxyEndpoint(spec.ProxyURL)
		if err != nil {
			return command, policy, err
		}
		policy.peer, err = windowsSandboxPackageFamily()
		if err != nil {
			return command, policy, err
		}
	}
	command.Env = windowsSandboxEnvironment(command.Env, toolchains, spec.ProxyURL, windowsRoot, system, scratch)
	return command, policy, nil
}

func windowsSandboxDirectory(path string) (string, error) {
	if !windowsSandboxLocal(path) {
		return "", fmt.Errorf("an absolute local directory is required")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if !windowsSandboxLocal(resolved) || !isWindowsDirectory(resolved) {
		return "", fmt.Errorf("%q does not resolve to an absolute local directory", path)
	}
	volumeRoot, err := windows.UTF16PtrFromString(filepath.VolumeName(resolved) + `\`)
	if err != nil || windows.GetDriveType(volumeRoot) != windows.DRIVE_FIXED {
		return "", fmt.Errorf("%q must be on a fixed local drive", path)
	}
	return resolved, nil
}

func windowsSandboxLocal(path string) bool {
	volume := filepath.VolumeName(path)
	return len(volume) == 2 && volume[1] == ':' && filepath.IsAbs(path) && !strings.Contains(path[len(volume):], ":")
}

func isWindowsDirectory(path string) bool {
	information, err := os.Stat(path)
	return err == nil && information.IsDir()
}

func windowsSandboxWithin(root, path string) bool {
	relative, err := filepath.Rel(strings.ToLower(root), strings.ToLower(path))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, `..\`)
}

func windowsSandboxProxyEndpoint(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" || parsed.Hostname() != "127.0.0.1" || parsed.Path != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", fmt.Errorf("Windows sandbox requires an IPv4 loopback HTTP proxy endpoint")
	}
	port, err := strconv.ParseUint(parsed.Port(), 10, 16)
	if err != nil || port < 49152 {
		return "", fmt.Errorf("Windows sandbox proxy must use a port in the package firewall range 49152–65535")
	}
	return "http://" + parsed.Host, nil
}

func windowsSandboxPackageFamily() (string, error) {
	var length uint32
	result, _, _ := getCurrentPackageFamily.Call(uintptr(unsafe.Pointer(&length)), 0)
	if result != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) || length <= 1 || length > 256 {
		return "", fmt.Errorf("Windows sandbox HTTPS requires launching Kingdom from its installed Windows package")
	}
	family := make([]uint16, length)
	result, _, _ = getCurrentPackageFamily.Call(uintptr(unsafe.Pointer(&length)), uintptr(unsafe.Pointer(&family[0])))
	if result != 0 {
		return "", fmt.Errorf("resolve Kingdom proxy package identity: %w", windows.Errno(result))
	}
	name := windows.UTF16ToString(family)
	if !strings.HasPrefix(name, "Kingdom.CLI_") {
		return "", fmt.Errorf("Windows sandbox HTTPS requires the Kingdom.CLI package identity")
	}
	return name, nil
}

func windowsSandboxEnvironment(inherited, toolchains []string, proxyURL, windowsRoot, system, scratch string) []string {
	// Only language/locale hints from the host bridge survive. cmd.exe and the
	// Windows loader need an authoritative SystemRoot and a constrained PATH.
	path := []string{system}
	for _, toolchain := range toolchains {
		path = append(path, filepath.Join(toolchain, "bin"), toolchain)
	}
	env := []string{
		"SYSTEMROOT=" + windowsRoot, "WINDIR=" + windowsRoot, "SYSTEMDRIVE=" + filepath.VolumeName(windowsRoot),
		"COMSPEC=" + filepath.Join(system, "cmd.exe"), "PATHEXT=.COM;.EXE;.BAT;.CMD",
		"PATH=" + strings.Join(path, ";"),
		"HOME=" + scratch, "USERPROFILE=" + scratch, "APPDATA=" + scratch, "LOCALAPPDATA=" + scratch,
		"TEMP=" + scratch, "TMP=" + scratch, "GIT_TERMINAL_PROMPT=0",
	}
	for _, entry := range inherited {
		name, _, _ := strings.Cut(entry, "=")
		if normalized := strings.ToUpper(name); normalized == "LANG" || normalized == "LC_ALL" || strings.HasPrefix(normalized, "LC_") {
			env = append(env, entry)
		}
	}
	if proxyURL != "" {
		env = append(env, "HTTPS_PROXY="+proxyURL, "HTTP_PROXY="+proxyURL)
	}
	return env
}

func createSuspendedSandboxedCommand(command Command, job windows.Handle, stdin, stdout, stderr *os.File) (windows.Handle, windows.Handle, int, windows.Handle, error) {
	if err := checkWindowsSandboxHost(command.Sandbox.ProxyURL != ""); err != nil {
		return 0, 0, 0, 0, err
	}
	command, policy, err := windowsSandboxCommand(command)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	encoded := encodeWindowsSandboxPolicy(policy)
	var securityEnvironment windows.Handle
	result, _, _ := psecCreate.Call(uintptr(unsafe.Pointer(&encoded[0])), uintptr(len(encoded)), psecTerminateOnClose, uintptr(unsafe.Pointer(&securityEnvironment)))
	runtime.KeepAlive(encoded)
	if int32(result) < 0 || securityEnvironment == 0 || securityEnvironment == windows.InvalidHandle {
		return 0, 0, 0, 0, fmt.Errorf("Windows rejected the ProcessContainer sandbox policy (HRESULT 0x%08x)", uint32(result))
	}
	if policy.proxy != "" {
		if err := verifyWindowsSandboxProxy(command, policy.proxy, securityEnvironment, job, stdin); err != nil {
			closeWindowsSecurityEnvironment(securityEnvironment)
			return 0, 0, 0, 0, err
		}
	}
	process, thread, pid, err := createSuspendedWindowsProcess(command, stdin, stdout, stderr, securityEnvironment, job)
	if err != nil {
		closeWindowsSecurityEnvironment(securityEnvironment)
		return 0, 0, 0, 0, fmt.Errorf("create suspended ProcessContainer shell: %w", err)
	}
	if err := verifyWindowsContainer(process, job); err != nil {
		_ = windows.TerminateProcess(process, 1)
		_, _ = windows.WaitForSingleObject(process, windows.INFINITE)
		_ = windows.CloseHandle(process)
		_ = windows.CloseHandle(thread)
		closeWindowsSecurityEnvironment(securityEnvironment)
		return 0, 0, 0, 0, err
	}
	return process, thread, pid, securityEnvironment, nil
}

// Require the actual policy to admit the broker and reject a different port
// owned by the same packaged executable. The trusted probe uses no broker
// credentials. Its 407 response makes no outbound request from the broker.
func verifyWindowsSandboxProxy(command Command, endpoint string, securityEnvironment, job windows.Handle, stdin *os.File) error {
	canary, finishCanary, err := startWindowsSandboxLoopbackCanary()
	if err != nil {
		return err
	}
	defer finishCanary()
	stdout, output, err := os.Pipe()
	if err != nil {
		return err
	}
	defer closeFiles(stdout, output)
	curl := `"` + filepath.Join(filepath.Dir(command.Path), "curl.exe") + `"`
	brokerProbe := curl + ` -q --silent --noproxy "" --proxy ` + endpoint + ` --connect-timeout 2 --max-time 3 --output NUL --write-out "%{http_connect}" https://kingdom-probe.invalid`
	command.Args = []string{"/C", brokerProbe + ` & ` + windowsSandboxDirectProbe(curl, canary)}
	command.Dir = command.Sandbox.ScratchDir
	process, thread, _, err := createSuspendedWindowsProcess(command, stdin, output, output, securityEnvironment, job)
	if err != nil {
		return fmt.Errorf("start Windows sandbox broker probe: %w", err)
	}
	defer windows.CloseHandle(process)
	defer windows.CloseHandle(thread)
	defer windows.TerminateProcess(process, 1)
	if err := verifyWindowsContainer(process, job); err != nil {
		return err
	}
	if _, err := windows.ResumeThread(thread); err != nil {
		return fmt.Errorf("release Windows sandbox broker probe: %w", err)
	}
	_ = output.Close()
	wait, err := windows.WaitForSingleObject(process, 8_000)
	if err != nil || wait != windows.WAIT_OBJECT_0 {
		return errors.New("Windows sandbox broker probe did not finish")
	}
	if active, err := windowsJobActive(job); err != nil || active != 0 {
		return errors.New("Windows sandbox broker probe did not leave its Job Object empty")
	}
	if finishCanary() {
		return errors.New("Windows ProcessContainer allowed a direct connection to an unrelated host loopback port in proxy mode")
	}
	response, err := io.ReadAll(io.LimitReader(stdout, 32))
	if err != nil || string(response) != "407" {
		return errors.New("Windows ProcessContainer could not reach the packaged Kingdom HTTPS broker. Check the installed package and run InstallSandboxFirewall.ps1")
	}
	return nil
}

func windowsSandboxDirectProbe(curl, endpoint string) string {
	return curl + ` -q --noproxy "*" --silent --fail --connect-timeout 2 --max-time 3 --output NUL http://` + endpoint
}

// Check the TCP handshake itself. A client that reaches the canary must fail
// the isolation check even when it receives no HTTP response.
func startWindowsSandboxLoopbackCanary() (string, func() bool, error) {
	listener, err := listenWindowsSandboxProbe()
	if err != nil {
		return "", nil, err
	}
	done := make(chan struct{})
	var connected bool
	go func() {
		defer close(done)
		connection, err := listener.Accept()
		if err == nil {
			connected = true
			_ = connection.Close()
		}
	}()
	return listener.Addr().String(), func() bool {
		_ = listener.Close()
		<-done
		return connected
	}, nil
}

func createWindowsProcessContainer(app, line, env, dir *uint16, startup windows.StartupInfo, flags uint32, securityEnvironment, job windows.Handle, info *windows.ProcessInformation) error {
	if job == 0 {
		return errors.New("Windows sandbox requires a process Job Object")
	}
	attributes, err := windows.NewProcThreadAttributeList(3)
	if err != nil {
		return err
	}
	defer attributes.Delete()
	if err := attributes.Update(procThreadAttributeSecurityEnvironment, unsafe.Pointer(&securityEnvironment), unsafe.Sizeof(securityEnvironment)); err != nil {
		return fmt.Errorf("attach the Windows process security environment: %w", err)
	}
	if err := attributes.Update(procThreadAttributeJobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return fmt.Errorf("attach the Windows sandbox process Job Object: %w", err)
	}
	handles := []windows.Handle{startup.StdInput, startup.StdOutput, startup.StdErr}
	for i := range handles {
		var inherited windows.Handle
		if err := windows.DuplicateHandle(windows.CurrentProcess(), handles[i], windows.CurrentProcess(), &inherited, 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return fmt.Errorf("duplicate sandbox stdio: %w", err)
		}
		defer windows.CloseHandle(inherited)
		handles[i] = inherited
	}
	if err := attributes.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), uintptr(len(handles))*unsafe.Sizeof(handles[0])); err != nil {
		return fmt.Errorf("restrict Windows sandbox inherited handles: %w", err)
	}
	startup.StdInput, startup.StdOutput, startup.StdErr = handles[0], handles[1], handles[2]
	startup.Cb = uint32(unsafe.Sizeof(windows.StartupInfoEx{}))
	extendedStartup := windows.StartupInfoEx{StartupInfo: startup, ProcThreadAttributeList: attributes.List()}
	return windows.CreateProcess(app, line, nil, nil, true, flags|windows.EXTENDED_STARTUPINFO_PRESENT, env, dir, &extendedStartup.StartupInfo, info)
}

func verifyWindowsContainer(process, job windows.Handle) error {
	var inJob int32
	result, _, callErr := isProcessInJob.Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&inJob)))
	if result == 0 {
		return fmt.Errorf("verify Windows sandbox Job Object membership: %w", callErr)
	}
	if inJob == 0 {
		return errors.New("Windows ProcessContainer shell is outside the guardian Job Object")
	}
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return fmt.Errorf("open Windows sandbox process token: %w", err)
	}
	defer token.Close()
	var isAppContainer, returned uint32
	if err := windows.GetTokenInformation(token, tokenIsAppContainer, (*byte)(unsafe.Pointer(&isAppContainer)), 4, &returned); err != nil {
		return fmt.Errorf("verify Windows sandbox process token: %w", err)
	}
	if isAppContainer == 0 || returned != 4 {
		return errors.New("Windows ProcessContainer did not create an AppContainer process")
	}
	return nil
}

func encodeWindowsSandboxPolicy(policy windowsSandboxPolicy) []byte {
	builder := flatbuffers.NewBuilder(1024)
	writable := windowsSandboxStringVector(builder, policy.writable)
	readOnly := windowsSandboxStringVector(builder, policy.readOnly)
	denied := windowsSandboxStringVector(builder, policy.denied)

	var capabilities, proxy, peer, egress flatbuffers.UOffsetT
	if policy.proxy != "" {
		capabilities = builder.CreateString("privateNetworkClientServer")
		peer = builder.CreateString(policy.peer)
		endpoint := builder.CreateString(policy.proxy)
		builder.StartObject(1) // ProxyInfo
		builder.PrependUOffsetTSlot(0, endpoint, 0)
		proxy = builder.EndObject()
	} else {
		builder.StartObject(3) // EndpointPolicy, default deny and no allow rules
		egress = builder.EndObject()
	}
	builder.StartObject(2) // IngressPolicy, default deny and host-loopback deny
	ingress := builder.EndObject()
	builder.StartObject(4) // NetworkPolicy
	builder.PrependUOffsetTSlot(0, proxy, 0)
	builder.PrependUOffsetTSlot(1, egress, 0)
	builder.PrependUOffsetTSlot(2, peer, 0)
	builder.PrependUOffsetTSlot(3, ingress, 0)
	network := builder.EndObject()

	builder.StartObject(9) // ProcessSecurityEnvironment
	builder.PrependUOffsetTSlot(7, network, 0)
	builder.PrependUOffsetTSlot(6, denied, 0)
	builder.PrependUOffsetTSlot(5, readOnly, 0)
	builder.PrependUOffsetTSlot(4, writable, 0)
	builder.PrependUint64Slot(3, 0xff, 0)   // All Job Object UI restriction flags
	builder.PrependBoolSlot(2, true, false) // Disable Win32k system calls
	builder.PrependUOffsetTSlot(1, capabilities, 0)
	builder.Prep(2, 4) // SchemaVersion struct
	builder.PrependUint16(1)
	builder.PrependUint16(1)
	builder.PrependStructSlot(0, builder.Offset(), 0)
	root := builder.EndObject()
	builder.FinishWithFileIdentifier(root, []byte("PSEC"))
	return builder.FinishedBytes()
}

func windowsSandboxStringVector(builder *flatbuffers.Builder, values []string) flatbuffers.UOffsetT {
	offsets := make([]flatbuffers.UOffsetT, len(values))
	for i, value := range values {
		offsets[i] = builder.CreateString(value)
	}
	builder.StartVector(4, len(offsets), 4)
	for i := len(offsets) - 1; i >= 0; i-- {
		builder.PrependUOffsetT(offsets[i])
	}
	return builder.EndVector(len(offsets))
}
