package processguardian

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSandboxSpecValidatesPathAndHiddenFolders(t *testing.T) {
	workspace := t.TempDir()
	tools := filepath.Join(t.TempDir(), "tools")
	for _, test := range []struct {
		name   string
		spec   SandboxSpec
		reject string
	}{
		{name: "folders in roots pass", spec: SandboxSpec{ToolchainRoots: []string{tools}, Path: []string{filepath.Join(tools, "bin")}, HiddenPaths: []string{filepath.Join(tools, "var")}}},
		{name: "relative PATH folder", spec: SandboxSpec{Path: []string{"bin"}}, reject: "absolute and clean"},
		{name: "PATH folder with a list separator", spec: SandboxSpec{Path: []string{filepath.Join(tools, "a"+string(filepath.ListSeparator)+"bin")}}, reject: "list separator"},
		{name: "hidden folder outside every root", spec: SandboxSpec{ToolchainRoots: []string{tools}, HiddenPaths: []string{filepath.Join(filepath.Dir(tools), "var")}}, reject: "inside a toolchain root"},
		{name: "hidden folder equal to its root", spec: SandboxSpec{ToolchainRoots: []string{tools}, HiddenPaths: []string{tools}}, reject: "inside a toolchain root"},
		{name: "toolchain variables pass", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"JAVA_HOME=" + filepath.Join(tools, "jdk"), "UV_PYTHON_INSTALL_DIR=" + tools, "UV_PYTHON_DOWNLOADS=never"}}},
		{name: "other variable", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"LD_PRELOAD=" + filepath.Join(tools, "lib.so")}}, reject: "not allowed"},
		{name: "variable set twice", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"JAVA_HOME=" + tools, "JAVA_HOME=" + tools}}, reject: "not allowed"},
		{name: "toolchain folder outside every root", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"JAVA_HOME=" + filepath.Dir(tools)}}, reject: "unsupported value"},
		{name: "Gradle daemon", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"GRADLE_OPTS=-Dorg.gradle.daemon=false"}}},
		{name: "other Gradle options", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"GRADLE_OPTS=-javaagent:/tmp/x.jar"}}, reject: "unsupported value"},
		{name: "version manager roots pass", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"PYENV_ROOT=" + tools, "RBENV_ROOT=" + tools, "NODENV_ROOT=" + tools, "GOENV_ROOT=" + tools, "JENV_ROOT=" + tools}}},
		{name: "version manager root outside every root", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"PYENV_ROOT=" + filepath.Dir(tools)}}, reject: "unsupported value"},
		{name: "downloads enabled", spec: SandboxSpec{ToolchainRoots: []string{tools}, Environment: []string{"UV_PYTHON_DOWNLOADS=automatic"}}, reject: "unsupported value"},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := test.spec
			spec.Workspace, spec.ScratchDir, spec.HomeDir = workspace, t.TempDir(), t.TempDir()
			err := validateSandboxSpec(Command{Path: "/bin/sh", Dir: workspace, Sandbox: &spec})
			if test.reject == "" && err != nil || test.reject != "" && (err == nil || !strings.Contains(err.Error(), test.reject)) {
				t.Fatalf("error %v, want %q", err, test.reject)
			}
		})
	}
}

// A command's JVMs may load only the agent from a toolchain root and repeat
// only its own proxy's credential.
func TestSandboxSpecValidatesJVMProxyVariables(t *testing.T) {
	tools := filepath.Join(t.TempDir(), "tools")
	agent := filepath.Join(tools, "java-agent", "agent.jar")
	ipv4 := ""
	if runtime.GOOS == "darwin" {
		ipv4 = " -Djava.net.preferIPv4Stack=true"
	}
	const proxy = "http://kingdom:secret@127.0.0.1:4242"
	for _, test := range []struct {
		name     string
		proxy    string
		variable func(temporary string) string
		reject   bool
	}{
		{name: "agent", proxy: proxy, variable: func(string) string { return "JAVA_TOOL_OPTIONS=-javaagent:" + agent + ipv4 }},
		{name: "agent without a proxy", variable: func(string) string { return "JAVA_TOOL_OPTIONS=-javaagent:" + agent + ipv4 }, reject: true},
		{name: "agent that isn't a jar", proxy: proxy, variable: func(string) string {
			return "JAVA_TOOL_OPTIONS=-javaagent:" + filepath.Join(tools, "java-agent", "agent.so") + ipv4
		}, reject: true},
		{name: "agent outside the toolchains", proxy: proxy, variable: func(string) string { return "JAVA_TOOL_OPTIONS=-javaagent:/tmp/agent.jar" + ipv4 }, reject: true},
		{name: "agent with more options", proxy: proxy, variable: func(string) string {
			return "JAVA_TOOL_OPTIONS=-javaagent:" + agent + ipv4 + " -Dhttps.proxyPassword=secret"
		}, reject: true},
		{name: "agent path with a space", proxy: proxy, variable: func(string) string { return "JAVA_TOOL_OPTIONS=-javaagent:" + filepath.Join(tools, "a b.jar") + ipv4 }, reject: true},
		{name: "proxy user", proxy: proxy, variable: func(string) string { return "KINGDOM_PROXY_USER=kingdom" }},
		{name: "proxy password", proxy: proxy, variable: func(string) string { return "KINGDOM_PROXY_PASSWORD=secret" }},
		{name: "another password", proxy: proxy, variable: func(string) string { return "KINGDOM_PROXY_PASSWORD=other" }, reject: true},
		{name: "password without a proxy", variable: func(string) string { return "KINGDOM_PROXY_PASSWORD=secret" }, reject: true},
		{name: "Maven settings", proxy: proxy, variable: func(temporary string) string {
			return "MAVEN_ARGS=-gs " + filepath.Join(temporary, "maven-proxy-123.xml")
		}},
		{name: "Maven settings elsewhere", proxy: proxy, variable: func(string) string { return "MAVEN_ARGS=-gs " + filepath.Join(tools, "maven-proxy-123.xml") }, reject: true},
		{name: "Maven settings in a subfolder", proxy: proxy, variable: func(temporary string) string {
			return "MAVEN_ARGS=-gs " + filepath.Join(temporary, "x", "maven-proxy-1.xml")
		}, reject: true},
		{name: "Maven arguments in the file name", proxy: proxy, variable: func(temporary string) string {
			return "MAVEN_ARGS=-gs " + filepath.Join(temporary, "maven-proxy- -o -Dx=y .xml")
		}, reject: true},
		{name: "more Maven arguments", proxy: proxy, variable: func(temporary string) string {
			return "MAVEN_ARGS=-gs " + filepath.Join(temporary, "maven-proxy-1.xml") + " -X"
		}, reject: true},
		{name: "Maven settings without a proxy", variable: func(temporary string) string {
			return "MAVEN_ARGS=-gs " + filepath.Join(temporary, "maven-proxy-1.xml")
		}, reject: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			workspace, scratch := t.TempDir(), t.TempDir()
			_, temporary := SandboxTemporaryDirectory(scratch)
			spec := SandboxSpec{Workspace: workspace, ScratchDir: scratch, HomeDir: t.TempDir(), ToolchainRoots: []string{tools},
				ProxyURL: test.proxy, Environment: []string{test.variable(temporary)}}
			err := validateSandboxSpec(Command{Path: "/bin/sh", Dir: workspace, Sandbox: &spec})
			if test.reject != (err != nil) {
				t.Fatalf("error %v, want rejected = %t", err, test.reject)
			}
		})
	}
}
