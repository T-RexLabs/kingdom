package processguardian

import (
	"path/filepath"
	"runtime"
)

// JavaAgentOptions is the JAVA_TOOL_OPTIONS value that loads the agent jar
// pointing a command's JVMs at its proxy. The JVM prints this variable, so it
// carries no credential. On macOS Java must connect over IPv4: Seatbelt's
// loopback grant doesn't match the IPv4-mapped address a dual-stack socket
// uses.
func JavaAgentOptions(jar string) string {
	options := "-javaagent:" + jar
	if runtime.GOOS == "darwin" {
		options += " -Djava.net.preferIPv4Stack=true"
	}
	return options
}

// MavenSettingsArguments is the MAVEN_ARGS value that gives Maven the global
// settings file name in scratch, at the path the command sees. Maven reads
// proxies only from settings files.
func MavenSettingsArguments(scratch, name string) string {
	_, temporary := SandboxTemporaryDirectory(scratch)
	return "-gs " + filepath.Join(temporary, name)
}
