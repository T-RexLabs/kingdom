package rexy

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/securefs"
)

const workflowReadLimit = 64 << 10

type workflowReadInput struct {
	Path string
}

func parseWorkflowRead(call workflowCall) (workflowReadInput, error) {
	var input workflowReadInput
	if err := decodeWorkflowStrings(call.Proposal.Arguments, map[string]*string{"path": &input.Path}); err != nil {
		return input, err
	}
	return input, validateWorkflowPath(input.Path, false)
}

// readWorkflowFile requires a trusted role-policy check for the specific call,
// in addition to the request grant. The root is pinned by the host, never by
// the model, and the filesystem open does not follow descendant links.
func readWorkflowFile(ctx context.Context, authority workflowNativeAuthority, identity providerexecution.RequestIdentity, root *securefs.Root, call workflowCall, authorize func(context.Context, workflowReadInput) error) (workflowNativeResult, error) {
	if call.Proposal.Name != "read" || authorize == nil {
		return workflowNativeResult{}, fmt.Errorf("Rexy read tool is not authorized")
	}
	input, err := parseWorkflowRead(call)
	if err != nil {
		return workflowNativeResult{}, err
	}
	if err := authorize(ctx, input); err != nil {
		return workflowNativeResult{}, err
	}
	return runAdmittedNative(ctx, authority, identity, call, func(ctx context.Context) (string, bool, error) {
		return readWorkflowText(ctx, root, input)
	})
}

func readWorkflowText(ctx context.Context, root *securefs.Root, input workflowReadInput) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	file, err := root.OpenRegular(filepath.FromSlash(input.Path))
	if err != nil {
		return "", false, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, workflowReadLimit+1))
	if err != nil {
		return "", false, err
	}
	truncated := len(data) > workflowReadLimit
	if truncated {
		data = data[:workflowReadLimit]
		// If the byte boundary cut a UTF-8 rune, leave that rune out.
		for i := 1; i < utf8.UTFMax && !utf8.Valid(data); i++ {
			data = data[:len(data)-1]
		}
	}
	if !utf8.Valid(data) || strings.ContainsRune(string(data), '\x00') {
		return "", false, fmt.Errorf("Rexy read requires a UTF-8 text file")
	}
	return string(data), truncated, nil
}
