package opencode

import (
	"context"
	"errors"
	"os"
	"strings"
)

// sandboxPreflightMessage recognizes native probe conditions without exposing
// paths, addresses or raw helper output in the run step.
func sandboxPreflightMessage(platform string, proxy bool, err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "The native shell sandbox check timed out. Check that the host can start the sandbox and retry the step."
	}
	diagnostic := err.Error()
	switch platform {
	case "linux":
		switch {
		case strings.Contains(diagnostic, "Bubblewrap was not found"), strings.Contains(diagnostic, "Bubblewrap 0.12 or newer is required"):
			return "The required version of Bubblewrap is unavailable. Install Bubblewrap 0.12 or newer in a system executable directory."
		case strings.Contains(diagnostic, "uid map"), strings.Contains(diagnostic, "No permissions to create a new namespace"), strings.Contains(diagnostic, "unprivileged user namespaces"):
			return "Bubblewrap could not create the user namespace for the shell sandbox. Use a Linux host that permits unprivileged user namespaces."
		case proxy && strings.Contains(diagnostic, "namespace relay"):
			return "Bubblewrap could not verify the connection to the approved HTTPS broker. Check that this host permits the sandbox network namespace and its local relay."
		default:
			return "Bubblewrap could not verify the shell sandbox. Check that Bubblewrap 0.12 or newer is installed and that the host permits unprivileged user namespaces."
		}
	case "darwin":
		switch {
		case proxy && strings.Contains(diagnostic, "host must be * or localhost"):
			return "This macOS Seatbelt version cannot enforce the exact IPv4 loopback broker address. Clear the shell HTTPS grants that apply to this step and restart Kingdom, or use a host that supports exact loopback filtering."
		case strings.Contains(diagnostic, "without a reachable non-loopback IPv4 interface"):
			return "Seatbelt could not verify that approved HTTPS access stays on loopback. Connect the host to a network with a reachable non-loopback IPv4 interface, or clear the shell HTTPS grants that apply to this step and restart Kingdom."
		case strings.Contains(diagnostic, "host endpoint denial was not verified"):
			return "Seatbelt could not verify that the shell sandbox blocks other host network endpoints. Use a macOS host that supports the required network restrictions."
		case strings.Contains(diagnostic, "broker connection"):
			return "The Seatbelt shell sandbox could not reach the local HTTPS broker. Check local network restrictions on this macOS host and retry."
		case strings.Contains(diagnostic, "processes kept exiting"), strings.Contains(diagnostic, "did not stop"):
			return "This Mac was too busy to verify the shell sandbox. Retry the step when it has less to do."
		case strings.Contains(diagnostic, "process tracking was not verified"):
			return "Kingdom could not verify that it can find and stop every process a shell command starts. Shell commands stay off on this macOS version. Update Kingdom, or use a macOS version that it supports."
		case strings.Contains(diagnostic, "file denial was not verified"), strings.Contains(diagnostic, "file write denial was not verified"), strings.Contains(diagnostic, "hardlink creation denial was not verified"), strings.Contains(diagnostic, "protected ancestor rename denial was not verified"), strings.Contains(diagnostic, "reserved file creation denial was not verified"):
			return "Seatbelt could not verify that the shell sandbox protects host files. Use a macOS host and filesystem that support the required file restrictions."
		case errors.Is(err, os.ErrNotExist) && strings.Contains(diagnostic, "sandbox-exec"):
			return "The Seatbelt executable required for shell containment is missing. Run this step on a macOS host with sandbox-exec available."
		default:
			return "Seatbelt could not verify the shell sandbox. Run this step on a macOS host that supports the required Seatbelt restrictions."
		}
	case "windows":
		switch {
		case strings.Contains(diagnostic, "requires launching Kingdom from its installed Windows package"), strings.Contains(diagnostic, "requires the Kingdom.CLI package identity"):
			return "The Windows shell sandbox cannot use the approved HTTPS broker from an unpackaged process. Launch Kingdom from its installed Windows package and retry."
		case proxy && strings.Contains(diagnostic, "InstallSandboxFirewall.ps1"):
			return "The Windows shell sandbox could not reach the approved HTTPS broker. Run InstallSandboxFirewall.ps1 for the installed Kingdom package and retry."
		case proxy:
			return "Windows ProcessContainer could not verify approved HTTPS access. Use a serviced Windows 11 host with PSEC 1.1 and launch Kingdom from its installed package after running InstallSandboxFirewall.ps1."
		default:
			return "Windows ProcessContainer could not verify the shell sandbox. Use a serviced Windows 11 host with PSEC 1.1."
		}
	default:
		return "The native shell sandbox is unavailable. Run this step on a supported host."
	}
}
