// Package preview runs a run's dev server, its live preview, under the
// process guardian: on demand, on a read-only workspace, served to this
// machine only.
package preview

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"kingdom/internal/core/schemas"
	"kingdom/internal/processguardian"
)

// DeclarationFile is where a run's folder declares its preview. Agents may
// write it; it is read again at every start.
const DeclarationFile = "kingdom.yaml"

const (
	defaultStartTimeout = 60 * time.Second
	maxDeclarationBytes = 64 << 10
)

// Declaration is how a run's dev server starts.
type Declaration struct {
	// Command runs in a shell, which expands $PORT.
	Command string
	// Dir is the folder the command runs in, relative to the run's folder.
	Dir string
	Env map[string]string
	// Ready is the path that answers once the server is up.
	Ready        string
	StartTimeout time.Duration
}

type declarationFile struct {
	Preview struct {
		Command      string            `yaml:"command"`
		Cwd          string            `yaml:"cwd"`
		Env          map[string]string `yaml:"env"`
		Ready        string            `yaml:"ready"`
		StartTimeout int               `yaml:"start_timeout"`
	} `yaml:"preview"`
}

// ReadDeclaration reads the preview that workspace declares. The file must be
// a regular file inside workspace, checked against Kingdom's schema.
func ReadDeclaration(workspace string) (Declaration, error) {
	raw, err := readWorkspaceFile(workspace, DeclarationFile)
	if errors.Is(err, fs.ErrNotExist) {
		return Declaration{}, fmt.Errorf("the run's folder has no %s that declares a preview", DeclarationFile)
	}
	if err != nil {
		return Declaration{}, err
	}
	var document any
	if err := yaml.Unmarshal(raw, &document); err != nil {
		return Declaration{}, fmt.Errorf("read %s: %w", DeclarationFile, err)
	}
	// The schema validates JSON values.
	encoded, err := json.Marshal(document)
	if err != nil {
		return Declaration{}, fmt.Errorf("read %s: %w", DeclarationFile, err)
	}
	var value any
	if err := json.Unmarshal(encoded, &value); err != nil {
		return Declaration{}, fmt.Errorf("read %s: %w", DeclarationFile, err)
	}
	schema, err := schemas.Compile("kingdom_project.schema.json")
	if err != nil {
		return Declaration{}, err
	}
	if err := schema.Validate(value); err != nil {
		return Declaration{}, fmt.Errorf("%s does not match its schema: %w", DeclarationFile, err)
	}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	var file declarationFile
	if err := decoder.Decode(&file); err != nil {
		return Declaration{}, fmt.Errorf("read %s: %w", DeclarationFile, err)
	}
	for name := range file.Preview.Env {
		if processguardian.SandboxSetsVariable(name) {
			return Declaration{}, fmt.Errorf("%s: env %s is set by Kingdom's sandbox", DeclarationFile, name)
		}
	}
	if cwd := file.Preview.Cwd; cwd != "" && !filepath.IsLocal(filepath.FromSlash(cwd)) {
		return Declaration{}, fmt.Errorf("%s: cwd %q must be a folder inside the run's folder", DeclarationFile, cwd)
	}
	declaration := Declaration{
		Command: strings.TrimSpace(file.Preview.Command), Dir: filepath.Clean(filepath.FromSlash(file.Preview.Cwd)),
		Env: file.Preview.Env, Ready: file.Preview.Ready, StartTimeout: time.Duration(file.Preview.StartTimeout) * time.Second,
	}
	if declaration.Ready == "" {
		declaration.Ready = "/"
	}
	if declaration.StartTimeout == 0 {
		declaration.StartTimeout = defaultStartTimeout
	}
	return declaration, nil
}

// readWorkspaceFile reads a small regular file inside workspace without
// following a link out of it.
func readWorkspaceFile(workspace, name string) ([]byte, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, fmt.Errorf("open the run's folder: %w", err)
	}
	defer root.Close()
	file, err := openRegular(root, name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxDeclarationBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxDeclarationBytes {
		return nil, fmt.Errorf("%s is larger than %d KiB", name, maxDeclarationBytes>>10)
	}
	return raw, nil
}

// regularOnly keeps file if it is a regular file and closes it otherwise.
func regularOnly(file *os.File, name string) (*os.File, error) {
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", name)
	}
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}
