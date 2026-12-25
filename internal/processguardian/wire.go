package processguardian

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type wireSpec struct {
	Version           string  `json:"version"`
	GuardID           string  `json:"guard_id"`
	Capability        string  `json:"capability"`
	RuntimeRoot       string  `json:"runtime_root"`
	Durable           bool    `json:"durable"`
	CancelGraceMS     int64   `json:"cancel_grace_ms"`
	CancelForceMS     int64   `json:"cancel_force_ms"`
	Command           Command `json:"command"`
	BrokerReservation []byte  `json:"broker_reservation,omitempty"`
	// ExtraFiles counts the Command.ExtraFiles the guardian inherited.
	ExtraFiles int `json:"extra_files,omitempty"`
}

type wireStatus struct {
	Type      string    `json:"type"`
	Ownership Ownership `json:"ownership,omitempty"`
	Result    Result    `json:"result,omitempty"`
	Error     string    `json:"error,omitempty"`
}

func newRandomHex(bytesLen int) (string, error) {
	buf := make([]byte, bytesLen)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func writeFrame(w io.Writer, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(payload) == 0 || len(payload) > maxWireBytes {
		return fmt.Errorf("guardian frame length %d is invalid", len(payload))
	}
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(payload)))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	_, err = w.Write(payload)
	return err
}

func readFrame(r io.Reader, value any) error {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	length := binary.BigEndian.Uint32(header[:])
	if length == 0 || length > maxWireBytes {
		return fmt.Errorf("guardian frame length %d is invalid", length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if decoder.More() {
		return fmt.Errorf("guardian frame contains trailing JSON")
	}
	return nil
}

func readControl(control io.Reader) (byte, error) {
	var value [1]byte
	_, err := io.ReadFull(control, value[:])
	return value[0], err
}

func validateWireSpec(spec wireSpec) error {
	if spec.Version != "v1" {
		return fmt.Errorf("unsupported guardian wire version %q", spec.Version)
	}
	if len(spec.GuardID) != 32 || len(spec.Capability) != 64 {
		return fmt.Errorf("invalid guardian identity")
	}
	if strings.TrimSpace(spec.Command.Path) == "" {
		return fmt.Errorf("guardian command path is required")
	}
	if spec.CancelGraceMS <= 0 || spec.CancelForceMS <= 0 {
		return fmt.Errorf("guardian cancellation periods must be positive")
	}
	if spec.ExtraFiles < 0 || spec.ExtraFiles > maxCommandExtraFiles {
		return fmt.Errorf("guardian command has %d extra files, at most %d are supported", spec.ExtraFiles, maxCommandExtraFiles)
	}
	if spec.Command.Sandbox != nil {
		return validateSandboxSpec(spec.Command)
	}
	return nil
}

func validateSandboxSpec(command Command) error {
	sandbox := command.Sandbox
	if !filepath.IsAbs(sandbox.Workspace) || !filepath.IsAbs(sandbox.ScratchDir) || !filepath.IsAbs(command.Dir) {
		return fmt.Errorf("sandbox workspace, scratch directory, and working directory must be absolute")
	}
	relative, err := filepath.Rel(sandbox.Workspace, command.Dir)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("sandbox working directory must be in the workspace")
	}
	for _, paths := range [][]string{sandbox.ProtectedPaths, sandbox.ConfiguredProtectedPaths, sandbox.ToolchainRoots} {
		for _, path := range paths {
			if !filepath.IsAbs(path) || filepath.Clean(path) != path {
				return fmt.Errorf("sandbox path must be absolute and clean")
			}
		}
	}
	for _, name := range sandbox.ReservedNames {
		if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, "/\\") {
			return fmt.Errorf("sandbox reserved name must be a single path component")
		}
	}
	if sandbox.ProxySocket != "" && (!filepath.IsAbs(sandbox.ProxySocket) || sandbox.ProxyURL == "") {
		return fmt.Errorf("sandbox proxy socket requires an absolute path and a proxy URL")
	}
	brokerPort := 0
	if sandbox.ProxyURL != "" {
		endpoint, err := url.Parse(sandbox.ProxyURL)
		if err != nil || endpoint.Scheme != "http" || endpoint.Hostname() != "127.0.0.1" || endpoint.User == nil ||
			endpoint.Path != "" || endpoint.RawQuery != "" || endpoint.Fragment != "" {
			return fmt.Errorf("invalid sandbox proxy endpoint")
		}
		password, present := endpoint.User.Password()
		port, err := strconv.ParseUint(endpoint.Port(), 10, 16)
		if err != nil || port == 0 || endpoint.User.Username() == "" || !present || password == "" {
			return fmt.Errorf("invalid sandbox proxy port or credentials")
		}
		brokerPort = int(port)
	}
	if len(sandbox.LoopbackPorts) > maxLoopbackPorts {
		return fmt.Errorf("sandbox has %d loopback ports, at most %d are supported", len(sandbox.LoopbackPorts), maxLoopbackPorts)
	}
	// Ports come from ReserveLoopbackPort. Privileged ports would need a
	// capability the Linux namespace init does not have.
	for index, grant := range sandbox.LoopbackPorts {
		if grant.Port < 1024 || grant.Port > 65535 || grant.Port == brokerPort ||
			slices.ContainsFunc(sandbox.LoopbackPorts[:index], func(other LoopbackPort) bool { return other.Port == grant.Port }) {
			return fmt.Errorf("sandbox loopback port %d must be a distinct unprivileged TCP port other than the broker's", grant.Port)
		}
	}
	return nil
}
