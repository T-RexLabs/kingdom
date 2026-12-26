package processguardian

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"kingdom/internal/securefs"
)

// Run homes live outside every project, because the sandbox denies Kingdom's
// state to commands after it grants their home. Each project's homes sit in a
// group folder that names the project's runtime root in its owner file, and
// the runtime root names its group in its pointer file. Any Kingdom can then
// tell a group whose project state is gone and remove it, so cleaning or
// deleting a project never leaves its homes behind.
const (
	runHomesPointer      = "run-homes"
	runHomesOwner        = "owner"
	runHomesGroupPrefix  = "project-"
	runHomesRemovePrefix = ".removing-"
)

// RunHomesRoot is the folder that holds every project's run homes: in the
// user's cache folder, on disk and usually on the same volume as projects, so
// package managers can link from their caches instead of copying.
func RunHomesRoot() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("find the user cache folder for run homes: %w", err)
	}
	return filepath.Join(cache, "kingdom", "homes"), nil
}

// ProjectRunHomes returns the folder in root for the run homes of the project
// whose guardian runtime is runtimeRoot, reusing the one its pointer names.
// The pointer is written before the folder and its owner file exist, so a
// sweep that finds an owner file always finds the pointer naming its group.
func ProjectRunHomes(runtimeRoot, root string) (string, error) {
	if !filepath.IsAbs(runtimeRoot) || !filepath.IsAbs(root) {
		return "", fmt.Errorf("runtime root and run homes folder must be absolute")
	}
	runtimeRoot, root = filepath.Clean(runtimeRoot), filepath.Clean(root)
	name, err := readRunHomesPointer(runtimeRoot)
	if err == nil && namedByAnotherProject(runtimeRoot, filepath.Join(root, name), name) {
		// A copied project carries the original's pointer. While the
		// original still names the group, the copy takes a group of its own.
		err = fs.ErrNotExist
	}
	if errors.Is(err, fs.ErrNotExist) {
		name, err = newRunHomesName(runHomesGroupPrefix)
		if err == nil {
			err = writeSmallFile(runtimeRoot, runHomesPointer, name)
		}
	}
	if err != nil {
		return "", fmt.Errorf("find the project's run homes: %w", err)
	}
	group := filepath.Join(root, name)
	if err := ensureRunHomesGroup(runtimeRoot, group); err != nil {
		return "", err
	}
	// A project that moved takes its group over: its old runtime root no
	// longer names it.
	if owner, err := readSmallFile(group, runHomesOwner); err != nil || owner != runtimeRoot {
		if err := writeSmallFile(group, runHomesOwner, runtimeRoot); err != nil {
			return "", fmt.Errorf("name the owner of the run homes folder: %w", err)
		}
	}
	return group, nil
}

// namedByAnotherProject reports whether the group's owner is another runtime
// root whose pointer still names the group.
func namedByAnotherProject(runtimeRoot, group, name string) bool {
	owner, err := readSmallFile(group, runHomesOwner)
	if err != nil || owner == runtimeRoot || !filepath.IsAbs(owner) {
		return false
	}
	pointer, err := readRunHomesPointer(owner)
	return err == nil && pointer == name
}

// ensureRunHomesGroup creates the group folder, and its owner file naming
// runtimeRoot when it has none, so a group a sweep removed is created again
// before a home goes into it. An owner is never replaced here.
func ensureRunHomesGroup(runtimeRoot, group string) error {
	if !filepath.IsAbs(runtimeRoot) || !validRunHomesName(filepath.Base(group), runHomesGroupPrefix) {
		return fmt.Errorf("invalid run homes folder %q for runtime root %q", group, runtimeRoot)
	}
	if err := os.MkdirAll(group, 0o700); err != nil {
		return fmt.Errorf("create run homes folder: %w", err)
	}
	_, err := readSmallFile(group, runHomesOwner)
	if errors.Is(err, fs.ErrNotExist) {
		err = writeSmallFile(group, runHomesOwner, filepath.Clean(runtimeRoot))
	}
	if err != nil {
		return fmt.Errorf("name the owner of the run homes folder: %w", err)
	}
	return nil
}

// SweepRunHomes removes the groups in root whose project no longer names
// them: its runtime root is gone, or holds a pointer to another group because
// the project was set up again. Live projects' groups are never touched, nor
// a group whose owner file isn't written yet. A group is renamed before it is
// removed, so a removal cut short is finished by the next sweep. A cancelled
// ctx stops the sweep before its next folder.
func SweepRunHomes(ctx context.Context, root string) error {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read run homes folder: %w", err)
	}
	var errs []error
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		name := entry.Name()
		if !entry.IsDir() {
			continue
		}
		switch {
		case validRunHomesName(name, runHomesRemovePrefix):
		case validRunHomesName(name, runHomesGroupPrefix):
			orphaned, err := runHomesGroupOrphaned(filepath.Join(root, name), name)
			if err != nil {
				errs = append(errs, err)
			}
			if !orphaned {
				continue
			}
		default:
			continue
		}
		errs = append(errs, removeRunHomesFolder(root, name))
	}
	return errors.Join(errs...)
}

func runHomesGroupOrphaned(group, name string) (bool, error) {
	owner, err := readSmallFile(group, runHomesOwner)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the owner of run homes folder %s: %w", name, err)
	}
	if !filepath.IsAbs(owner) || filepath.Clean(owner) != owner {
		return false, fmt.Errorf("run homes folder %s names an invalid owner", name)
	}
	pointer, err := readRunHomesPointer(owner)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the run homes of %s: %w", owner, err)
	}
	return pointer != name, nil
}

// removeRunHomesFolder claims a folder, a group or one a sweep began to
// remove, under a fresh name, so that two sweeps never remove the same
// folder, then removes it.
func removeRunHomesFolder(root, name string) error {
	claimed, err := newRunHomesName(runHomesRemovePrefix)
	if err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(root, name), filepath.Join(root, claimed)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("claim run homes folder %s: %w", name, err)
	}
	if err := removeUnusedTree(filepath.Join(root, claimed)); err != nil {
		return fmt.Errorf("remove run homes folder %s: %w", name, err)
	}
	return nil
}

func readRunHomesPointer(runtimeRoot string) (string, error) {
	name, err := readSmallFile(runtimeRoot, runHomesPointer)
	if err == nil && !validRunHomesName(name, runHomesGroupPrefix) {
		return "", fmt.Errorf("invalid run homes pointer %q", name)
	}
	return name, err
}

func newRunHomesName(prefix string) (string, error) {
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(id), nil
}

func validRunHomesName(name, prefix string) bool {
	id, ok := strings.CutPrefix(name, prefix)
	if !ok || len(id) != 16 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

// readSmallFile reads a one-line file without following links.
func readSmallFile(directory, name string) (string, error) {
	root, err := securefs.OpenRoot(directory)
	if err != nil {
		return "", err
	}
	defer root.Close()
	data, err := root.ReadRegular(name, 4096)
	return strings.TrimSpace(string(data)), err
}

func writeSmallFile(directory, name, value string) error {
	root, err := securefs.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.ReplaceRegular(name, []byte(value+"\n"), 0o600, 0o700, time.Now())
}
