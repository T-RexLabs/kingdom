package trackedfs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"kingdom/internal/securefs"
)

// Protected paths belong to VCS or runtime/tool state. They are never visited,
// regardless of entry type, and cannot be published as project artifacts.
var protectedRootSegments = map[string]struct{}{
	".git":              {},
	".hg":               {},
	".svn":              {},
	".jj":               {},
	".kingdom":          {},
	".opencode":         {},
	".playwright-cli":   {},
	".playwright-mcp":   {},
	".tmp":              {},
	"kd-sandbox":        {},
	"kingdom-artifacts": {},
}

// Generated directories are excluded from project content, not reserved paths.
// Regular files with these names remain eligible, and links remain visible to
// identity-checked restore cleanup without following their targets. They are
// installed packages, virtual environments and build caches.
var generatedDirectoryNames = map[string]struct{}{
	"node_modules":  {},
	".venv":         {},
	"__pycache__":   {},
	".pytest_cache": {},
	".ruff_cache":   {},
	".mypy_cache":   {},
	".tox":          {},
	".nox":          {},
	".terraform":    {},
	".next":         {},
	".nuxt":         {},
	".svelte-kit":   {},
	".turbo":        {},
	".parcel-cache": {},
}

// GeneratedDirectoryNames lists the generated directory names, sorted.
func GeneratedDirectoryNames() []string {
	return slices.Sorted(maps.Keys(generatedDirectoryNames))
}

// How Kingdom records what is at a path. A link is project content of its own:
// its target text is kept, and never followed.
const (
	TypeFile = "file"
	TypeLink = "link"
)

// LinkModeBits is recorded for every link, because links have no permissions of
// their own.
const LinkModeBits = 0o644

type Metadata struct {
	SizeBytes  int64
	ModeBits   int64
	ModifiedNS int64
}

type TrackedFile struct {
	RelativePath string
	Metadata     Metadata
}

// TrackedEntry is a non-directory entry discovered through a pinned workspace
// root. Its identity lets callers safely remove only the entry they observed.
// Dir is its pinned parent directory, where Name reaches it without walking
// from the root again. Dir is valid only while the entry is being visited.
type TrackedEntry struct {
	RelativePath string
	Name         string
	Dir          *securefs.Root
	Type         securefs.EntryType
	Identity     securefs.FileIdentity
}

func NormalizeRelativePath(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	clean := filepath.ToSlash(filepath.Clean(trimmed))
	clean = strings.TrimPrefix(clean, "./")
	if clean == "." || clean == "" {
		return ""
	}
	return clean
}

func IsProtectedRelativePath(path string) bool {
	normalized := NormalizeRelativePath(path)
	if normalized == "" {
		return false
	}
	segments := strings.Split(normalized, "/")
	for _, segment := range segments {
		if _, ok := protectedRootSegments[segment]; ok {
			return true
		}
	}
	return false
}

func ShouldSkipDirectory(path string) bool {
	for _, segment := range strings.Split(NormalizeRelativePath(path), "/") {
		if _, protected := protectedRootSegments[segment]; protected {
			return true
		}
		if _, generated := generatedDirectoryNames[segment]; generated {
			return true
		}
	}
	return false
}

// OpenCode loads these files on its own when an agent reads or searches anything
// near them, so Kingdom refuses all those calls when one is outside the folder.
// A link that ends there is of no use to an agent and would stop its work.
const instructionsName = "agents.md"

var ignoreNames = map[string]struct{}{".gitignore": {}, ".ignore": {}, ".rgignore": {}}

// RecordedType returns how an entry is recorded, or "" when it is not project
// content. A link named like an excluded directory stands for that directory.
// Windows may refuse to create links, so Kingdom does not record them there.
func RecordedType(root *securefs.Root, path string, entryType securefs.EntryType) (string, error) {
	if entryType == securefs.EntryTypeRegular {
		return TypeFile, nil
	}
	if entryType != securefs.EntryTypeSymlink || runtime.GOOS == "windows" || ShouldSkipDirectory(path) {
		return "", nil
	}
	name := strings.ToLower(filepath.Base(path))
	_, ignore := ignoreNames[name]
	if name != instructionsName && !ignore {
		return TypeLink, nil
	}
	inside, err := endsInside(root.Name(), path)
	if err != nil {
		return "", err
	}
	if inside || (name == instructionsName && endsAbove(root.Name(), path)) {
		return TypeLink, nil
	}
	return "", nil
}

// endsInside follows a link to its end and reports whether it stays in the
// folder all the way. An absolute target does not, because agents work in copies
// of the folder. A missing target does.
func endsInside(folder, path string) (bool, error) {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return false, err
	}
	defer root.Close()
	_, err = root.Stat(path)
	return err == nil || errors.Is(err, fs.ErrNotExist), nil
}

// endsAbove reports whether a link ends in a folder that contains this one, like
// the shared AGENTS.md of a repository. OpenCode does not load that with a read.
func endsAbove(folder, path string) bool {
	target, err := filepath.EvalSymlinks(filepath.Join(folder, path))
	if err != nil {
		return false
	}
	folder, err = filepath.EvalSymlinks(folder)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(filepath.Dir(target), folder)
	return err == nil && relative != "." && filepath.IsLocal(relative)
}

func MetadataFromInfo(info fs.FileInfo) Metadata {
	if info == nil {
		return Metadata{}
	}
	modeBits := int64(info.Mode().Perm())
	return Metadata{
		SizeBytes:  info.Size(),
		ModeBits:   modeBits,
		ModifiedNS: info.ModTime().UnixNano(),
	}
}

// VisitTrackedFiles streams regular files without collecting the tree. Links are
// left out.
func VisitTrackedFiles(ctx context.Context, root string, visit func(TrackedFile) error) error {
	cleanRoot := strings.TrimSpace(root)
	if cleanRoot == "" {
		return fmt.Errorf("tracked root is required")
	}
	pinned, err := securefs.OpenRoot(cleanRoot)
	if err != nil {
		return err
	}
	defer pinned.Close()
	return VisitTrackedEntriesRoot(ctx, pinned, func(entry TrackedEntry) error {
		if entry.Type != securefs.EntryTypeRegular {
			return nil
		}
		file, err := entry.Dir.OpenRegular(entry.Name)
		if err != nil {
			return err
		}
		info, err := file.Stat()
		_ = file.Close()
		if err != nil {
			return err
		}
		return visit(TrackedFile{RelativePath: entry.RelativePath, Metadata: MetadataFromInfo(info)})
	})
}

// VisitTrackedEntriesRoot visits non-directory entries in filesystem order,
// retaining only the active directory stack and fixed-size enumeration pages.
// Each directory is opened once, below its already pinned parent.
func VisitTrackedEntriesRoot(ctx context.Context, root *securefs.Root, visit func(TrackedEntry) error) error {
	if root == nil {
		return fmt.Errorf("tracked root is required")
	}
	var walk func(*securefs.Root, string) error
	walk = func(dir *securefs.Root, directory string) error {
		return dir.IterateDir(ctx, "", func(entry securefs.Entry) error {
			relativePath := entry.Name
			if directory != "" {
				relativePath = directory + "/" + entry.Name
			}
			if entry.Type == securefs.EntryTypeDirectory {
				if ShouldSkipDirectory(relativePath) {
					return nil
				}
				child, err := dir.OpenDirRoot(entry.Name)
				if err != nil {
					return err
				}
				defer child.Close()
				return walk(child, relativePath)
			}
			if IsProtectedRelativePath(relativePath) {
				return nil
			}
			return visit(TrackedEntry{RelativePath: relativePath, Name: entry.Name, Dir: dir, Type: entry.Type, Identity: entry.Identity})
		})
	}
	if err := walk(root, ""); err != nil {
		return fmt.Errorf("walk tracked files: %w", err)
	}
	return nil
}

func ResolveWithinRoot(root, relativePath string) (string, error) {
	cleanRoot := strings.TrimSpace(root)
	if cleanRoot == "" {
		return "", fmt.Errorf("root path is required")
	}
	normalized := NormalizeRelativePath(relativePath)
	if normalized == "" {
		return "", fmt.Errorf("relative path is required")
	}
	absRoot, err := filepath.Abs(cleanRoot)
	if err != nil {
		return "", fmt.Errorf("resolve root path: %w", err)
	}
	resolved := filepath.Join(absRoot, filepath.FromSlash(normalized))
	absResolved, err := filepath.Abs(resolved)
	if err != nil {
		return "", fmt.Errorf("resolve target path: %w", err)
	}
	if absResolved != absRoot && !strings.HasPrefix(absResolved, absRoot+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes root: %q", relativePath)
	}
	return absResolved, nil
}
