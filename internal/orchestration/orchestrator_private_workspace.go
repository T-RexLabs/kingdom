package orchestration

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"kingdom/internal/runtimefs"
	"kingdom/internal/timestamporder"
	"kingdom/internal/workspace"
)

var errWorkspaceBusy = errors.New("workspace input is not ready")

type preparedNodeWorkspace struct {
	WorkspacePath       string
	ProjectRootBoundary string
	BaseSnapshotID      string
	CleanupMarkedAt     string
}

// pinAttemptWorkspaceInput runs during admission, before asynchronous copying.
// Persisting the upstream snapshot here prevents delayed workers or replay from
// silently switching to a later builder's implementation.
func (o *orchestrationLoop) pinAttemptWorkspaceInput(ctx context.Context, run runSnapshot, node nodeDefinition, attempt nodeAttempt, attemptID string) error {
	if executionSpecForNode(node.NodeID, node.NodeClass).WorkspaceKind != workspacePrivateSnapshot {
		return nil
	}
	base, _, err := o.loadAttemptSnapshotIDs(ctx, attemptID)
	if err != nil {
		return err
	}
	if base != "" {
		return nil
	}
	snapshotID, err := o.inspectionInputSnapshot(ctx, run, node)
	if err != nil {
		return err
	}
	if snapshotID == "" {
		return nil
	} // A standalone inspection has source input.
	updated, err := o.db.ExecContext(ctx, `UPDATE attempt_executions SET base_snapshot_id = ?
		WHERE attempt_id = ? AND state = 'queued' AND lease_owner = ? AND lease_version = ?
		AND COALESCE(base_snapshot_id, '') = '' AND `+timestamporder.ComparisonSQL("lease_expires_at", "?", ">"), snapshotID, attemptID, attempt.LeaseOwner, attempt.LeaseVersion, o.now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("pin inspection input: %w", err)
	}
	n, err := updated.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errWorkspaceBusy
	}
	return nil
}

func (o *orchestrationLoop) inspectionInputSnapshot(ctx context.Context, run runSnapshot, node nodeDefinition) (string, error) {
	nodes, edges, err := o.loadWorkflowGraph(ctx, run)
	if err != nil {
		return "", err
	}
	latest, err := o.loadLatestAttempts(ctx, run.RunID)
	if err != nil {
		return "", err
	}
	definitions := make(map[string]nodeDefinition, len(nodes))
	for _, n := range nodes {
		definitions[n.NodeID] = n
	}
	parents := make(map[string][]string)
	for _, edge := range edges {
		if edge.On != "needs_rework" {
			parents[edge.ToNodeID] = append(parents[edge.ToNodeID], edge.FromNodeID)
		}
	}
	queue := append([]string(nil), parents[node.NodeID]...)
	seen := make(map[string]bool)
	selected := ""
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		ancestor := definitions[id]
		kind := executionSpecForNode(ancestor.NodeID, ancestor.NodeClass).WorkspaceKind
		if kind == workspaceCanonical || kind == workspacePrivateSnapshot {
			a, exists := latest[id]
			if !exists || a.NodeStatus != "succeeded" {
				return "", errWorkspaceBusy
			}
			base, result, err := o.loadAttemptSnapshotIDs(ctx, composeAttemptID(run.RunID, id, a.Attempt))
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return "", err
			}
			candidate := base
			if kind == workspaceCanonical {
				candidate = result
			}
			if candidate != "" {
				if selected == "" {
					selected = candidate
				} else if selected != candidate {
					contains, err := o.snapshotContainsAncestor(ctx, run.RunID, candidate, selected)
					if err != nil {
						return "", err
					}
					if contains {
						selected = candidate
					} else {
						contains, err = o.snapshotContainsAncestor(ctx, run.RunID, selected, candidate)
						if err != nil {
							return "", err
						}
						if !contains {
							return "", fmt.Errorf("inspection inputs have divergent snapshot lineage")
						}
					}
				}
				continue
			}
		}
		queue = append(queue, parents[id]...)
	}
	if selected != "" {
		return selected, nil
	}
	// Source-only custom inspection workflows need no canonical writer target.
	if o.fsStore == nil {
		return "", nil
	}
	target, err := o.fsStore.GetExecutionTarget(ctx, run.RunID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if target.State != "trusted" {
		return "", errWorkspaceBusy
	}
	return target.TrustedSnapshotID, nil
}

// Snapshot manifest parents describe bounded storage overlays and disappear on
// compaction. Attempt input/result links preserve the implementation's lineage.
// Keep each recursive row outside the indexed lookup, rather than scanning all
// of a run's attempts for every ancestor.
const snapshotCausalLineageQuery = `WITH RECURSIVE lineage(snapshot_id) AS (
	SELECT snapshot_id FROM filesystem_snapshots WHERE snapshot_id = ? AND run_id = ?
	UNION
	SELECT a.base_snapshot_id FROM lineage l CROSS JOIN attempt_executions a
	WHERE a.run_id = ? AND a.result_snapshot_id = l.snapshot_id AND a.result_snapshot_id <> '' AND a.base_snapshot_id <> ''
) SELECT EXISTS(SELECT 1 FROM lineage WHERE snapshot_id = ?)`

func (o *orchestrationLoop) snapshotContainsAncestor(ctx context.Context, runID, snapshotID, ancestorID string) (bool, error) {
	var found bool
	err := o.db.QueryRowContext(ctx, snapshotCausalLineageQuery, snapshotID, runID, runID, ancestorID).Scan(&found)
	return found, err
}

// The caller owns the canonical target reservation. Private materialization
// runs outside that reservation; Git run initialization briefly reserves it.
func (o *orchestrationLoop) prepareNodeWorkspace(ctx context.Context, run runSnapshot, node nodeDefinition, attempt nodeAttempt, attemptID string) (preparedNodeWorkspace, error) {
	kind := executionSpecForNode(node.NodeID, node.NodeClass).WorkspaceKind
	resume, err := o.loadDispatchResume(ctx, attempt.NodeRunID)
	if err != nil {
		return preparedNodeWorkspace{}, err
	}
	if resume != nil && kind != workspaceCanonical {
		return preparedNodeWorkspace{}, fmt.Errorf("resume requires the run's canonical workspace")
	}
	if kind == workspaceCanonical {
		workspace, err := o.resolveExecutionWorkspaceContextForMode(ctx, run.RunID, run.PublishMode)
		if err != nil {
			return preparedNodeWorkspace{}, err
		}
		if strings.TrimSpace(workspace.ExecutionRoot) == "" {
			return preparedNodeWorkspace{}, fmt.Errorf("execution root is required")
		}
		if resume != nil {
			if err := o.requireResumeWorkspace(ctx, workspace, *resume); err != nil {
				return preparedNodeWorkspace{}, err
			}
		}
		if err := o.recordAttemptSnapshotBase(ctx, attemptID, workspace.TrustedSnapshotID, attempt.LeaseOwner, attempt.LeaseVersion); err != nil {
			return preparedNodeWorkspace{}, err
		}
		if o.fsStore != nil {
			if err := o.fsStore.UpdateExecutionTargetState(ctx, run.RunID, "attempt_dirty", workspace.TrustedSnapshotID, "", o.now().UTC().Format(time.RFC3339Nano)); err != nil {
				return preparedNodeWorkspace{}, err
			}
		}
		// Cancellation may interrupt restoration between files. Publish ownership
		// before the first destructive write so recovery cannot trust a partial tree.
		if resume != nil {
			err = o.seedResumeWorkspace(ctx, workspace, *resume)
		} else {
			err = o.prepareExecutionWorkspaceContext(ctx, workspace.ExecutionRoot, workspace)
		}
		if err != nil {
			return preparedNodeWorkspace{}, err
		}
		return preparedNodeWorkspace{WorkspacePath: workspace.ExecutionRoot, ProjectRootBoundary: workspace.ProjectRootBoundary, BaseSnapshotID: workspace.TrustedSnapshotID}, nil
	}
	base, _, err := o.loadAttemptSnapshotIDs(ctx, attemptID)
	if err != nil {
		return preparedNodeWorkspace{}, err
	}
	if kind == workspacePrivateSource || base == "" {
		path, marker, err := o.resolveResponseOnlyWorkspacePath(ctx, run.RunID, attemptID, run.PublishMode)
		return preparedNodeWorkspace{WorkspacePath: path, ProjectRootBoundary: path, CleanupMarkedAt: marker}, err
	}
	if o.fsStore == nil {
		return preparedNodeWorkspace{}, fmt.Errorf("runtime filesystem store is required for inspection input")
	}
	if normalizePublishMode(run.PublishMode) == PublishModeGitWorktree {
		path, marker, err := o.preparePrivateGitWorkspace(ctx, run.RunID, attemptID, base)
		return preparedNodeWorkspace{WorkspacePath: path, ProjectRootBoundary: path, BaseSnapshotID: base, CleanupMarkedAt: marker}, err
	}
	markedAt := o.now().UTC().Format(time.RFC3339Nano)
	path, err := o.fsStore.PrepareResponseOnlyWorkspace(ctx, run.RunID, attemptID, markedAt)
	if err != nil {
		return preparedNodeWorkspace{}, err
	}
	cloned, err := o.withRunFolderAt(ctx, run.RunID, base, func(target runtimefs.RunExecutionTarget) (bool, error) {
		return o.fsStore.CloneSnapshot(ctx, base, target.ExecutionRoot, o.fsStore.RunFolderRecord(run.RunID), path)
	})
	if errors.Is(err, runtimefs.ErrCloneSourceChanged) {
		return preparedNodeWorkspace{}, errWorkspaceBusy
	}
	if err != nil {
		return preparedNodeWorkspace{}, fmt.Errorf("clone inspection input: %w", err)
	}
	if !cloned {
		if err := o.fsStore.MaterializeSnapshot(ctx, base, path); err != nil {
			return preparedNodeWorkspace{}, fmt.Errorf("materialize inspection input: %w", err)
		}
	}
	if err := o.ensureOpenCodeProjectBoundary(ctx, path, false); err != nil {
		return preparedNodeWorkspace{}, err
	}
	return preparedNodeWorkspace{WorkspacePath: path, ProjectRootBoundary: path, BaseSnapshotID: base, CleanupMarkedAt: markedAt}, nil
}

func (o *orchestrationLoop) privateAttemptWorkspacePath(ctx context.Context, run runSnapshot, attemptID string) (string, error) {
	root := o.fsStore.ResponseOnlyWorkspaceRoot(run.RunID, attemptID)
	if normalizePublishMode(run.PublishMode) != PublishModeGitWorktree {
		return root, nil
	}
	if o.runWorktrees == nil {
		return "", fmt.Errorf("run worktree store is required")
	}
	record, err := o.runWorktrees.GetByRun(ctx, run.RunID)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "repository", filepath.FromSlash(record.ProjectRelPath)), nil
}

// Private Git checkouts have their own index, refs, objects and configuration.
// They are disposable directories, not registered worktrees of the builder.
func (o *orchestrationLoop) preparePrivateGitWorkspace(ctx context.Context, runID, attemptID, snapshotID string) (string, string, error) {
	if o.fsStore == nil || o.runWorktrees == nil {
		return "", "", fmt.Errorf("runtime workspace stores are required")
	}
	unlock, available := o.tryLockRunWorkspace(runID)
	if !available {
		return "", "", errWorkspaceBusy
	}
	_, err := o.ensureRunWorktree(ctx, o.yoloRoot, runID)
	unlock()
	if err != nil {
		return "", "", err
	}
	record, err := o.runWorktrees.GetByRun(ctx, runID)
	if err != nil {
		return "", "", err
	}
	markedAt := o.now().UTC().Format(time.RFC3339Nano)
	container, err := o.fsStore.PrepareResponseOnlyWorkspace(ctx, runID, attemptID, markedAt)
	if err != nil {
		return "", "", err
	}
	checkout := filepath.Join(container, "repository")
	git := func(args ...string) error {
		_, err := runPrivateGit(ctx, nil, args...)
		return err
	}
	if err := git("clone", "--quiet", "--local", "--no-hardlinks", "--no-checkout", "--", record.MainWorktreeRoot, checkout); err != nil {
		return "", "", err
	}
	// A scoped .git pointer must retain the clone's full index/worktree root.
	// Ordinary clones have no linked-worktree backpointer for Git to infer it.
	if err := git("-C", checkout, "config", "core.worktree", checkout); err != nil {
		return "", "", err
	}
	project := filepath.Join(checkout, filepath.FromSlash(record.ProjectRelPath))
	if snapshotID == "" {
		target, targetErr := o.fsStore.GetExecutionTarget(ctx, runID)
		if targetErr == nil {
			snapshotID = target.TrustedSnapshotID
		} else if !errors.Is(targetErr, sql.ErrNoRows) {
			return "", "", targetErr
		}
	}
	cloned := false
	if snapshotID != "" {
		cloned, err = o.clonePrivateGitWorkspace(ctx, runID, record, snapshotID, checkout, project)
		if errors.Is(err, runtimefs.ErrCloneSourceChanged) {
			return "", "", errWorkspaceBusy
		}
		if err != nil {
			return "", "", err
		}
	}
	if !cloned {
		if err := git("-C", checkout, "checkout", "--quiet", "--detach", record.SeedCommitOID); err != nil {
			return "", "", err
		}
		if snapshotID != "" {
			if err := o.fsStore.RestoreSnapshot(ctx, snapshotID, project, runtimefs.FileRecord{}); err != nil {
				return "", "", err
			}
		}
	}
	if err := o.ensureOpenCodeProjectBoundary(ctx, project, true); err != nil {
		return "", "", err
	}
	return project, markedAt, nil
}

// withRunFolderAt runs clone on the run's own folder while it provably holds
// snapshotID: the run's workspace is shared, so no builder is prepared or saved
// meanwhile, and its target is trusted at that snapshot, so no builder runs in
// it. It reports false when the folder is busy or holds something else; the
// caller then copies the snapshot itself.
func (o *orchestrationLoop) withRunFolderAt(ctx context.Context, runID, snapshotID string, clone func(runtimefs.RunExecutionTarget) (bool, error)) (bool, error) {
	unlock, available := o.tryShareRunWorkspace(runID)
	if !available {
		return false, nil
	}
	defer unlock()
	target, err := o.fsStore.GetExecutionTarget(ctx, runID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if target.State != "trusted" || target.TrustedSnapshotID != snapshotID {
		return false, nil
	}
	return clone(target)
}

// clonePrivateGitWorkspace fills a private checkout made with --no-checkout by
// cloning the run worktree's project, instead of checking out the seed and
// restoring the snapshot over it, and gives Git the same view of it.
//
// The checkout takes the run worktree's index, which must still hold exactly
// the seed. Its stat data stays valid for every file the builder left as the
// seed had it, because a clone keeps each file's size and modification time;
// core.checkStat=minimal makes Git compare only those, since the inode and
// change time are the clone's own. Files the builder changed, known from the
// run's snapshots, lose their stat data, so Git compares their content. Of the
// seed's files the clone leaves out, those the builder deleted stay deleted,
// and the others, outside the project or under paths no snapshot holds, are
// checked out from the index. It reports false, with nothing checked out, when
// the copy must be made by checking out the seed.
func (o *orchestrationLoop) clonePrivateGitWorkspace(ctx context.Context, runID string, record workspace.RunWorktreeRecord, snapshotID, checkout, project string) (bool, error) {
	index, err := runPrivateGit(ctx, nil, "-C", checkout, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return false, err
	}
	index = strings.TrimSpace(index)
	var changes builderChanges
	cloned, err := o.withRunFolderAt(ctx, runID, snapshotID, func(target runtimefs.RunExecutionTarget) (bool, error) {
		runIndex, err := runPrivateGit(ctx, nil, "-C", record.WorktreePath, "rev-parse", "--path-format=absolute", "--git-path", "index")
		if err != nil {
			return false, err
		}
		data, err := os.ReadFile(strings.TrimSpace(runIndex))
		if err != nil {
			return false, err
		}
		if err := os.WriteFile(index, data, 0o644); err != nil {
			return false, err
		}
		cloned := false
		if usable, err := seedIndexIsUsable(ctx, checkout, record.SeedCommitOID); err == nil && usable {
			if changes, err = o.builderChangesSince(ctx, target.SourceSnapshotID, snapshotID, record.ProjectRelPath); err != nil {
				return false, err
			}
			if err := os.MkdirAll(project, 0o755); err != nil {
				return false, err
			}
			if cloned, err = o.fsStore.CloneSnapshot(ctx, snapshotID, target.ExecutionRoot, o.fsStore.RunFolderRecord(runID), project); err != nil {
				return false, err
			}
		}
		if !cloned {
			if err := os.Remove(index); err != nil {
				return false, err
			}
		}
		return cloned, nil
	})
	if err != nil || !cloned {
		return false, err
	}
	for _, args := range [][]string{
		{"config", "core.checkStat", "minimal"},
		{"config", "core.trustctime", "false"},
		{"update-ref", "--no-deref", "HEAD", record.SeedCommitOID},
	} {
		if _, err := runPrivateGit(ctx, nil, append([]string{"-C", checkout}, args...)...); err != nil {
			return false, err
		}
	}
	staged, err := runPrivateGit(ctx, nil, "-C", checkout, "ls-files", "--stage", "-z")
	if err != nil {
		return false, err
	}
	var restat strings.Builder
	for _, entry := range strings.Split(staged, "\x00") {
		if _, path, found := strings.Cut(entry, "\t"); found && changes.changed[path] {
			restat.WriteString(entry + "\x00")
		}
	}
	if restat.Len() > 0 {
		// Adding an entry again with its own blob and mode drops its stat data.
		if _, err := runPrivateGit(ctx, strings.NewReader(restat.String()), "-C", checkout, "update-index", "-z", "--index-info"); err != nil {
			return false, err
		}
	}
	missing, err := runPrivateGit(ctx, nil, "-C", checkout, "ls-files", "--deleted", "-z")
	if err != nil {
		return false, err
	}
	var checkoutPaths strings.Builder
	for _, path := range strings.Split(missing, "\x00") {
		if path != "" && !changes.deleted[path] {
			checkoutPaths.WriteString(path + "\x00")
		}
	}
	if checkoutPaths.Len() > 0 {
		if _, err := runPrivateGit(ctx, strings.NewReader(checkoutPaths.String()), "-C", checkout, "checkout-index", "--index", "--force", "-z", "--stdin"); err != nil {
			return false, err
		}
	}
	return true, nil
}

// builderChanges holds, by path in the repository, what the snapshot changed
// and deleted relative to the seed.
type builderChanges struct {
	changed map[string]bool
	deleted map[string]bool
}

// builderChangesSince compares the run's source snapshot, the seed as the run
// worktree first held it, with snapshotID.
func (o *orchestrationLoop) builderChangesSince(ctx context.Context, sourceSnapshotID, snapshotID, projectRelPath string) (builderChanges, error) {
	changes := builderChanges{changed: map[string]bool{}, deleted: map[string]bool{}}
	prefix := ""
	if rel := filepath.ToSlash(filepath.Clean(projectRelPath)); rel != "." {
		prefix = rel + "/"
	}
	err := o.fsStore.VisitSnapshotDiff(ctx, sourceSnapshotID, snapshotID, func(entry runtimefs.SnapshotDiffEntry) error {
		if entry.EntryType == "delete" {
			changes.deleted[prefix+entry.Path] = true
		} else {
			changes.changed[prefix+entry.Path] = true
		}
		return nil
	})
	return changes, err
}

// seedIndexIsUsable reports whether the index of the checkout at root holds
// exactly the seed and marks no entry to be skipped or assumed unchanged. An
// agent may have staged changes in the run worktree, a sparse checkout skips
// entries, and an index that depends on files of the run worktree's own Git
// directory, such as a split index, cannot be read here.
func seedIndexIsUsable(ctx context.Context, root, seed string) (bool, error) {
	if same, err := indexIsTree(ctx, root, seed); err != nil || !same {
		return false, err
	}
	tagged, err := runPrivateGit(ctx, nil, "-C", root, "ls-files", "-v", "-z")
	if err != nil {
		return false, err
	}
	for _, entry := range strings.Split(tagged, "\x00") {
		if entry != "" && !strings.HasPrefix(entry, "H ") {
			return false, nil
		}
	}
	return true, nil
}

// indexIsTree reports whether the index of the checkout at root holds exactly
// the tree of commit, without looking at its files.
func indexIsTree(ctx context.Context, root, commit string) (bool, error) {
	_, err := runPrivateGit(ctx, nil, "-C", root, "diff-index", "--cached", "--quiet", commit)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

func runPrivateGit(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
	command := exec.CommandContext(ctx, "git", args...)
	command.Stdin = stdin
	var stderr strings.Builder
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("prepare private Git workspace: git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(output), nil
}
