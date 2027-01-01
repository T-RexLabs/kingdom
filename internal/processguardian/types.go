// Package processguardian owns short-lived provider command trees.
package processguardian

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"
)

// LaunchError reports a failed gated launch after the guardian had already
// acknowledged ownership. OwnershipPersisted records successful acknowledgement
// by the caller's durable launch gate, requiring durable ingestion of Result.
// False means persistence was not confirmed, not that the database is empty. A
// persistence failure retains its cause and stopped-tree result; any uncertain
// durable ownership remains subject to the caller's reconciliation rules.
type LaunchError struct {
	Cause              error
	Result             Result
	OwnershipPersisted bool
}

func (e *LaunchError) Error() string { return fmt.Sprintf("guardian launch failed: %v", e.Cause) }
func (e *LaunchError) Unwrap() error { return e.Cause }

const (
	HiddenGuardianMode = "--kingdom-process-guardian"
	HiddenGateMode     = "--kingdom-process-gate"
	HiddenSandboxMode  = "--kingdom-process-sandbox"

	maxWireBytes = 4 << 20

	// maxCommandExtraFiles bounds Command.ExtraFiles, so each launcher keeps
	// its own descriptors at fixed numbers above them.
	maxCommandExtraFiles = 4

	// maxLoopbackPorts bounds SandboxSpec.LoopbackPorts. A command needs a
	// few; each adds a held descriptor and a relay.
	maxLoopbackPorts = 8

	// maxHostPorts bounds SandboxSpec.HostPorts, the allowed apps on this
	// machine. Each adds a relay on Linux and no descriptor.
	maxHostPorts = 32
)

// Failure codes that callers tell apart.
const (
	// FailureCancelled means the owner stopped the command.
	FailureCancelled = "provider_cancelled"
	// FailureDescendantLeak means the command ended but left processes behind,
	// which the guardian stopped.
	FailureDescendantLeak = "provider_descendant_leak"
	// FailureInboundPortExposed means the guardian could no longer keep the
	// command's inbound port to loopback, such as when the port was taken on
	// a new network address, so it stopped the command.
	FailureInboundPortExposed = "provider_inbound_port_exposed"
)

// Command contains the guarded executable metadata supplied over private
// pipes. Prompt/input payload belongs on Handle.Stdin, never in Args or the
// bounded guardian wire specification.
type Command struct {
	Path    string
	Args    []string
	Dir     string
	Env     []string
	Sandbox *SandboxSpec `json:",omitempty"`
	// ExtraFiles become the command's descriptors 3, 4, and so on, as with
	// exec.Cmd, at most maxCommandExtraFiles. They reach the command through
	// every launcher and no other process keeps them. The caller owns its
	// copies. macOS and Linux only.
	ExtraFiles []*os.File `json:"-"`
}

// SandboxSpec comes from the trusted command bridge. All filesystem paths
// are absolute host paths. An empty ProxyURL requests network isolation.
type SandboxSpec struct {
	Workspace      string
	ProtectedPaths []string
	// ReservedNames are discovered by the Linux guardian under its pinned workspace.
	ReservedNames []string `json:",omitempty"`
	// ConfiguredProtectedPaths identify host state whose absence must not
	// cause its protection to be skipped inside a writable projection.
	ConfiguredProtectedPaths []string `json:",omitempty"`
	// ToolchainRoots are host folders the command may read and run.
	ToolchainRoots []string
	// Path lists the folders searched before the platform's SystemPath, in
	// order. Each lies in a ToolchainRoot or a system folder.
	Path []string `json:",omitempty"`
	// HiddenPaths are folders inside ToolchainRoots the command cannot read.
	HiddenPaths []string `json:",omitempty"`
	// Environment names the toolchains in ToolchainRoots that their programs
	// find through a variable, such as JAVA_HOME.
	Environment []string `json:",omitempty"`
	// ScratchDir is the request's temporary directory, private to its
	// commands. HomeDir is the run's home directory, shared by every command
	// of the run, so package caches persist across its steps.
	ScratchDir string
	HomeDir    string
	// ReadOnlyWorkspace lets the command read the workspace but write only
	// in its scratch, its home and the folders named WritableNames, at any
	// depth. Reserved and protected paths stay out of reach inside them.
	// Linux and Windows grant the named folders that exist at launch, so the
	// caller creates the ones the command needs first.
	ReadOnlyWorkspace bool     `json:",omitempty"`
	WritableNames     []string `json:",omitempty"`
	// Variables are NAME=value entries the command gets besides the ones the
	// sandbox sets, which they cannot replace.
	Variables []string `json:",omitempty"`
	// TrackScratch records the application-owned scratch and home before release.
	TrackScratch bool `json:"-"`
	ProxyURL     string
	ProxySocket  string
	// BrokerReservation is shared with the native guardian and kept away
	// from the shell. The caller owns its copy.
	BrokerReservation *os.File `json:"-"`
	// BrokerPortHold holds the broker's port on every IPv4 and IPv6 address
	// on macOS, where Seatbelt grants the port on every local address.
	BrokerPortHold *os.File `json:"-"`
	// LoopbackPorts are host ports on IPv4 loopback that the command may
	// connect to. Every other address stays unreachable. macOS and Linux only.
	LoopbackPorts []LoopbackPort `json:",omitempty"`
	// HostPorts are the ports of apps on this machine that the person allowed
	// the command to reach directly, with any protocol. Unlike LoopbackPorts
	// they are not Kingdom's and carry no hold: whatever listens there is the
	// app they allowed. macOS grants each on both loopback addresses, Linux
	// relays it to 127.0.0.1; Windows refuses them.
	HostPorts []int `json:",omitempty"`
	// Chromium marks a Chromium browser, which on macOS registers a Mach
	// rendezvous service under its own process ID for its helpers. Linux
	// needs nothing for it; Windows refuses it.
	Chromium bool `json:",omitempty"`
	// InboundPort is the one TCP port on which the command may serve the
	// host, on loopback only.
	InboundPort *InboundPort `json:",omitempty"`
}

// InboundPort lets the host connect to the command's listener on Port.
type InboundPort struct {
	Port int
	// Socket owns Port for the command's life, as
	// commandsandbox.ReserveInboundPort makes it, and the guardian keeps it
	// until the command is proven stopped. The caller owns its copy.
	//   - macOS: a hold on [::]:Port. The command listens on 127.0.0.1 or ::1
	//     itself, and the guardian also holds Port on every other address of
	//     this Mac, so the command cannot serve the network.
	//   - Linux: a listener on 127.0.0.1:Port. The guardian relays each
	//     connection to the command's listener on Port in its own network
	//     namespace.
	//   - Windows: none. The command listens itself; under construction.
	Socket *os.File `json:"-"`
}

// LoopbackPort grants TCP connections to 127.0.0.1:Port.
type LoopbackPort struct {
	Port int
	// Hold owns Port on every IPv4 and IPv6 address of this Mac, as
	// commandsandbox.ReserveLoopbackPort makes it. macOS requires it, because
	// Seatbelt grants a port on every local address; the guardian keeps it
	// until the command is proven stopped. Linux relays exactly 127.0.0.1:Port
	// and refuses a hold. The caller owns its copy.
	Hold *os.File `json:"-"`
}

// Ownership identifies the process group acknowledged before the caller lets
// the gated command exec. Parent-side code persists this before Start returns.
type Ownership struct {
	GuardID               string
	GuardianPID           int
	GuardianIdentityToken string
	ChildPID              int
	ChildIdentityToken    string
	TreeID                int
	TreeIdentityToken     string
	Platform              string
	QuiescenceCapability  string
}

// Result is available only once the command tree is demonstrably quiescent.
type Result struct {
	Ownership
	ExitCode       int
	ExitSignal     int
	Forced         bool
	Quiescent      bool
	EvidenceSHA256 string
	EvidenceJSON   string `json:"evidence_json"`
	FailureCode    string
	FailureText    string
}

// PersistOwnership is the parent-side durable launch gate. The guardian never
// receives a database handle; a failure keeps the provider command gated.
type PersistOwnership func(context.Context, Ownership) error

type Config struct {
	Executable  string
	RuntimeRoot string
	CancelGrace time.Duration
	CancelForce time.Duration
}

// Runner starts one guardian process per command.
type Runner struct {
	executable  string
	runtimeRoot string
	cancelGrace time.Duration
	cancelForce time.Duration
}

// Handle owns a single started guardian command.
type Handle interface {
	GuardID() string
	// Stdin writes bytes to the guarded child. Close it to deliver EOF; a write
	// error on an open stream cancels the guarded process tree.
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	Stderr() io.ReadCloser
	Cancel(context.Context) error
	Wait(context.Context) (Result, error)
}
