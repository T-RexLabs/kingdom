package rexy

import (
	"context"
	"errors"
	"path"
	"path/filepath"

	"kingdom/internal/securefs"
)

const (
	workflowWalkEntries = 8192
	workflowWalkDepth   = 32
)

// walkWorkflowFiles only visits authorized regular files. Directory access is
// separately authorized, including each recursive descent.
func walkWorkflowFiles(ctx context.Context, root *securefs.Root, directory string, authorize func(context.Context, string) error, visit func(string) error) error {
	entries := 0
	depthLimited := false
	var walk func(string, int) error
	walk = func(directory string, depth int) error {
		return root.IterateDir(ctx, filepath.FromSlash(directory), func(entry securefs.Entry) error {
			if entries == workflowWalkEntries {
				return securefs.ErrLimitExceeded
			}
			entries++
			child := path.Join(directory, entry.Name)
			if validateWorkflowPath(child, false) != nil {
				return nil
			}
			if entry.Type != securefs.EntryTypeRegular && entry.Type != securefs.EntryTypeDirectory {
				return nil
			}
			if err := authorize(ctx, child); err != nil {
				if errors.Is(err, ErrWorkflowPathDenied) {
					return ctx.Err()
				}
				return err
			}
			if entry.Type == securefs.EntryTypeRegular {
				return visit(child)
			}
			if depth == workflowWalkDepth {
				depthLimited = true
				return nil
			}
			return walk(child, depth+1)
		})
	}
	if err := walk(directory, 0); err != nil {
		return err
	}
	if depthLimited {
		return securefs.ErrLimitExceeded
	}
	return ctx.Err()
}
