package rexy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/securefs"
)

const workflowEditLimit = 64 << 10

type workflowEditInput struct {
	path      string
	operation string
	oldText   string
	newText   string
}

func workflowEditOffer() workflowTool {
	return workflowTool{
		Name:        "edit",
		Version:     "1",
		Description: "Edit a bounded UTF-8 file in an existing workspace directory. Use create with empty old_text to create a new file, or replace with nonempty old_text that occurs exactly once. An empty new_text deletes just the matching text.",
		Arguments:   json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"operation":{"type":"string","enum":["create","replace"]},"old_text":{"type":"string"},"new_text":{"type":"string"}},"required":["path","operation","old_text","new_text"],"additionalProperties":false}`),
	}
}

func parseWorkflowEdit(call workflowCall) (workflowEditInput, error) {
	var input workflowEditInput
	fields := map[string]*string{
		"path": &input.path, "operation": &input.operation,
		"old_text": &input.oldText, "new_text": &input.newText,
	}
	if err := decodeWorkflowStrings(call.Proposal.Arguments, fields); err != nil {
		return workflowEditInput{}, err
	}
	if err := validateWorkflowPath(input.path, false); err != nil {
		return workflowEditInput{}, err
	}
	if len(input.oldText) > workflowEditLimit || len(input.newText) > workflowEditLimit ||
		strings.ContainsRune(input.oldText, 0) || strings.ContainsRune(input.newText, 0) {
		return workflowEditInput{}, fmt.Errorf("Rexy edit requires bounded text without NUL bytes")
	}
	switch input.operation {
	case "create":
		if input.oldText != "" {
			return workflowEditInput{}, fmt.Errorf("Rexy edit create requires empty old_text")
		}
	case "replace":
		if input.oldText == "" {
			return workflowEditInput{}, fmt.Errorf("Rexy edit replace requires nonempty old_text")
		}
	default:
		return workflowEditInput{}, fmt.Errorf("Rexy edit operation must be create or replace")
	}
	return input, nil
}

func editWorkflowFile(ctx context.Context, authority workflowNativeAuthority, identity providerexecution.RequestIdentity, root *securefs.Root, call workflowCall, authorize func(context.Context, string) error) (workflowNativeResult, error) {
	input, err := parseWorkflowEdit(call)
	if err != nil {
		return workflowNativeResult{}, err
	}
	if err := authorize(ctx, input.path); err != nil {
		return workflowNativeResult{}, err
	}
	return runAdmittedNative(ctx, authority, identity, call, func(ctx context.Context) (string, bool, error) {
		if err := applyWorkflowEdit(ctx, root, input); err != nil {
			return "", false, err
		}
		return "File contains the requested edit.", false, nil
	})
}

func applyWorkflowEdit(ctx context.Context, root *securefs.Root, input workflowEditInput) error {
	path := filepath.FromSlash(input.path)
	// Give the restore primitives only the leaf, so they cannot repair or create
	// ancestors. File and command turns must not overlap in this workspace.
	parent := root
	if directory := filepath.Dir(path); directory != "." {
		var err error
		parent, err = root.OpenDirRoot(directory)
		if err != nil {
			return err
		}
		defer parent.Close()
	}
	leaf := filepath.Base(path)
	if input.operation == "replace" {
		return replaceWorkflowText(ctx, parent, leaf, input.oldText, input.newText)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := parent.CreateRegularExact(leaf, []byte(input.newText), 0o644, 0)
	return err
}

type workflowEditBuffer struct {
	data bytes.Buffer
}

func (b *workflowEditBuffer) Write(p []byte) (int, error) {
	if len(p) > workflowEditLimit-b.data.Len() {
		return 0, securefs.ErrLimitExceeded
	}
	return b.data.Write(p)
}

func replaceWorkflowText(ctx context.Context, parent *securefs.Root, leaf, oldText, newText string) error {
	var original workflowEditBuffer
	identity, info, err := parent.CopyRegular(ctx, leaf, &original)
	if err != nil {
		return err
	}
	data := original.data.Bytes()
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return fmt.Errorf("Rexy edit cannot replace text in a non-text file")
	}
	text := string(data)
	start := strings.Index(text, oldText)
	if start < 0 || strings.Contains(text[start+1:], oldText) {
		return fmt.Errorf("Rexy edit requires exactly one match for old_text")
	}
	if len(text)-len(oldText)+len(newText) > workflowEditLimit {
		return securefs.ErrLimitExceeded
	}
	replacement := text[:start] + newText + text[start+len(oldText):]
	return parent.ReplaceRegularFrom(ctx, leaf, func(w io.Writer) error {
		if _, err := io.WriteString(w, replacement); err != nil {
			return err
		}
		// Detect changes made since the original read. This is not a CAS against
		// external writers; Kingdom keeps its own workspace actions serialized.
		_, current, err := parent.ReadRegularIdentified(leaf, workflowEditLimit)
		if err != nil {
			return err
		}
		if current != identity {
			return securefs.ErrIdentityMismatch
		}
		return nil
	}, info.Mode().Perm(), 0, time.Now())
}
