package bootstrapassets

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"kingdom/internal/core/workflow"
	"kingdom/internal/dbmigrations"
	"kingdom/policies"
)

//go:embed files/workflows/*.json
var embeddedFiles embed.FS

const (
	workflowAssetDir = "files/workflows"

	policyDirName    = "policies"
	workflowDirName  = "workflows"
	migrationDirName = "migrations"

	// The Kingdom home holds local secrets, the database, and logs, so it
	// ignores itself and never ends up in the project's Git history.
	gitIgnoreFileName = ".gitignore"
	gitIgnoreContent  = "# Created by Kingdom. This folder holds local secrets and run data.\n*\n"
)

type WorkflowSeed struct {
	Name       string
	WorkflowID string
	Definition map[string]any
}

func WriteScaffold(root string, force bool) error {
	if strings.TrimSpace(root) == "" {
		return fmt.Errorf("scaffold root is required")
	}

	targetRoot := filepath.Clean(root)
	if err := os.MkdirAll(targetRoot, 0o755); err != nil {
		return fmt.Errorf("create scaffold root: %w", err)
	}

	if err := writeScaffoldFile(filepath.Join(targetRoot, gitIgnoreFileName), []byte(gitIgnoreContent), force); err != nil {
		return err
	}
	if err := writeDir(policies.Defaults, ".", filepath.Join(targetRoot, policyDirName), force); err != nil {
		return err
	}
	if err := writeDir(embeddedFiles, workflowAssetDir, filepath.Join(targetRoot, workflowDirName), force); err != nil {
		return err
	}
	if err := writeMigrations(filepath.Join(targetRoot, migrationDirName), force); err != nil {
		return err
	}

	return nil
}

func ReadWorkflowSeed(name string) ([]byte, error) {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		return nil, fmt.Errorf("workflow seed name is required")
	}

	raw, err := readAssetFile(cleanName)
	if err != nil {
		return nil, fmt.Errorf("read workflow seed %q: %w", cleanName, err)
	}
	return raw, nil
}

// ListWorkflowSeeds returns each bundled workflow followed by its gate
// variants (without review, without validation, without both), which are
// derived from it rather than kept as files.
func ListWorkflowSeeds() ([]WorkflowSeed, error) {
	names, err := listAssetFiles(embeddedFiles, workflowAssetDir)
	if err != nil {
		return nil, fmt.Errorf("list workflow seeds: %w", err)
	}

	var seeds []WorkflowSeed
	for _, name := range names {
		raw, err := readAssetFile(name)
		if err != nil {
			return nil, fmt.Errorf("read workflow seed %q: %w", name, err)
		}

		var definition workflow.Definition
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&definition); err != nil {
			return nil, fmt.Errorf("decode workflow seed %q: %w", name, err)
		}
		if strings.TrimSpace(definition.WorkflowID) == "" {
			return nil, fmt.Errorf("workflow seed %q is missing workflow_id", name)
		}

		for _, seedDefinition := range append([]workflow.Definition{definition}, workflow.GateVariants(definition)...) {
			seed, err := newWorkflowSeed(seedDefinition)
			if err != nil {
				return nil, fmt.Errorf("encode workflow seed %q: %w", seedDefinition.WorkflowID, err)
			}
			seeds = append(seeds, seed)
		}
	}

	return seeds, nil
}

func newWorkflowSeed(definition workflow.Definition) (WorkflowSeed, error) {
	raw, err := json.Marshal(definition)
	if err != nil {
		return WorkflowSeed{}, err
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return WorkflowSeed{}, err
	}
	return WorkflowSeed{Name: definition.WorkflowID + ".json", WorkflowID: definition.WorkflowID, Definition: fields}, nil
}

func writeDir(source fs.FS, sourceDir string, targetDir string, force bool) error {
	entries, err := listAssetFiles(source, sourceDir)
	if err != nil {
		return fmt.Errorf("read asset dir %q: %w", sourceDir, err)
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("create target dir %q: %w", targetDir, err)
	}

	for _, name := range entries {
		content, readErr := fs.ReadFile(source, path.Join(sourceDir, name))
		if readErr != nil {
			return fmt.Errorf("read asset file %q: %w", path.Join(sourceDir, name), readErr)
		}

		if err := writeScaffoldFile(filepath.Join(targetDir, name), content, force); err != nil {
			return err
		}
	}

	return nil
}

func writeMigrations(targetDir string, force bool) error {
	names, err := dbmigrations.List()
	if err != nil {
		return fmt.Errorf("read migration assets: %w", err)
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("create target dir %q: %w", targetDir, err)
	}

	for _, name := range names {
		content, err := dbmigrations.Read(name)
		if err != nil {
			return fmt.Errorf("read migration asset %q: %w", name, err)
		}

		if err := writeScaffoldFile(filepath.Join(targetDir, name), content, force); err != nil {
			return err
		}
	}

	return nil
}

// writeScaffoldFile keeps an existing file, which may hold the operator's
// edits, unless force is set.
func writeScaffoldFile(targetPath string, content []byte, force bool) error {
	if !force {
		if _, err := os.Stat(targetPath); err == nil {
			return nil
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("stat target %q: %w", targetPath, err)
		}
	}

	if err := os.WriteFile(targetPath, content, 0o644); err != nil {
		return fmt.Errorf("write target %q: %w", targetPath, err)
	}
	return nil
}

func readAssetFile(name string) ([]byte, error) {
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		return nil, fmt.Errorf("asset name is required")
	}
	raw, err := fs.ReadFile(embeddedFiles, path.Join(workflowAssetDir, cleanName))
	if err != nil {
		return nil, fmt.Errorf("read embedded asset %q: %w", path.Join(workflowAssetDir, cleanName), err)
	}
	return raw, nil
}

// listAssetFiles returns the file names in dir, sorted, as fs.ReadDir gives them.
func listAssetFiles(source fs.FS, dir string) ([]string, error) {
	entries, err := fs.ReadDir(source, dir)
	if err != nil {
		return nil, fmt.Errorf("read embedded asset dir %q: %w", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		names = append(names, entry.Name())
	}
	return names, nil
}
