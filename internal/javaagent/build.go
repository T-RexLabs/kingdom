// Package javaagent builds the Java agent that points a sandboxed command's
// JVMs at its HTTPS proxy. Kingdom carries the agent's source and compiles it
// with the JDK it shares with commands, so neither its build nor its
// repository needs a JDK or a binary jar.
package javaagent

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

//go:embed ProxyAgent.java
var source []byte

const (
	className  = "kingdom.sandbox.ProxyAgent"
	jarPrefix  = "kingdom-proxy-agent-"
	compileFor = "8" // The oldest JVM a command may start must load the agent.
)

// Directory is where built agents are kept: in the user's cache folder, next
// to the run homes.
func Directory() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("find the user cache folder for the Java agent: %w", err)
	}
	return filepath.Join(cache, "kingdom", "java-agent"), nil
}

// Build returns the agent jar in directory, by its real path, compiling it
// with jdk's javac the first time this build of the agent is needed. Jars of
// other builds are kept: another running Kingdom may still give them to its
// commands, and a JVM whose agent jar is gone doesn't start.
func Build(ctx context.Context, jdk, directory string) (string, error) {
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return "", fmt.Errorf("create the Java agent folder: %w", err)
	}
	// Sandboxes grant folders by their real path.
	directory, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return "", fmt.Errorf("resolve the Java agent folder: %w", err)
	}
	// JAVA_TOOL_OPTIONS splits on spaces.
	if strings.ContainsFunc(directory, unicode.IsSpace) {
		return "", fmt.Errorf("the Java agent folder %q contains a space, which JAVA_TOOL_OPTIONS can't carry", directory)
	}
	jar := filepath.Join(directory, jarPrefix+buildID()+".jar")
	if info, err := os.Stat(jar); err == nil && info.Mode().IsRegular() {
		return jar, nil
	}
	work, err := os.MkdirTemp("", "kingdom-java-agent-")
	if err != nil {
		return "", fmt.Errorf("create the Java agent build folder: %w", err)
	}
	defer os.RemoveAll(work)
	if err := compile(ctx, jdk, work); err != nil {
		return "", err
	}
	archive, err := packageClasses(filepath.Join(work, "classes"))
	if err != nil {
		return "", err
	}
	staged, err := os.CreateTemp(directory, ".agent-*.jar")
	if err != nil {
		return "", fmt.Errorf("write the Java agent: %w", err)
	}
	defer os.Remove(staged.Name())
	_, err = staged.Write(archive)
	if closeErr := staged.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(staged.Name(), 0o644)
	}
	if err != nil {
		return "", fmt.Errorf("write the Java agent: %w", err)
	}
	if err := os.Rename(staged.Name(), jar); err != nil {
		return "", fmt.Errorf("install the Java agent: %w", err)
	}
	return jar, nil
}

// buildID names one build of the agent: its source and how it is compiled
// and packaged.
func buildID() string {
	sum := sha256.Sum256(fmt.Appendf(source, "\x00%s\x00%s", compileFor, className))
	return hex.EncodeToString(sum[:6])
}

func compile(ctx context.Context, jdk, work string) error {
	file := filepath.Join(work, "ProxyAgent.java")
	if err := os.WriteFile(file, source, 0o600); err != nil {
		return fmt.Errorf("write the Java agent source: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	javac := exec.CommandContext(ctx, filepath.Join(jdk, "bin", "javac"),
		"--release", compileFor, "-nowarn", "-Xlint:-options", "-d", filepath.Join(work, "classes"), file)
	if output, err := javac.CombinedOutput(); err != nil {
		return fmt.Errorf("compile the Java agent with %s: %w: %s", javac.Path, err, strings.TrimSpace(string(output)))
	}
	return nil
}

// packageClasses writes the compiled classes into a jar whose manifest names
// the agent's premain class.
func packageClasses(classes string) ([]byte, error) {
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	manifest, err := writer.Create("META-INF/MANIFEST.MF")
	if err != nil {
		return nil, err
	}
	if _, err := fmt.Fprintf(manifest, "Manifest-Version: 1.0\r\nPremain-Class: %s\r\n\r\n", className); err != nil {
		return nil, err
	}
	err = filepath.WalkDir(classes, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(classes, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		file, err := writer.Create(filepath.ToSlash(name))
		if err != nil {
			return err
		}
		_, err = file.Write(data)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("package the Java agent: %w", err)
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("package the Java agent: %w", err)
	}
	return archive.Bytes(), nil
}
