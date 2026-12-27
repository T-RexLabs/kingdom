package rexy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/securefs"
)

const (
	workflowGlobMatches = 256
)

type workflowGlobInput struct {
	directory string
	pattern   string
}

func workflowGlobOffer() workflowTool {
	return workflowTool{
		Name: "glob", Version: "1",
		Description: "Find files recursively under a workspace-relative directory (use . for the root), matching a basename pattern such as *.go. Results are bounded.",
		Arguments:   json.RawMessage(`{"type":"object","properties":{"directory":{"type":"string"},"pattern":{"type":"string"}},"required":["directory","pattern"],"additionalProperties":false}`),
	}
}

func parseWorkflowGlob(call workflowCall) (workflowGlobInput, error) {
	var input workflowGlobInput
	fields := map[string]*string{"directory": &input.directory, "pattern": &input.pattern}
	if err := decodeWorkflowStrings(call.Proposal.Arguments, fields); err != nil {
		return input, err
	}
	if err := validateWorkflowPath(input.directory, true); err != nil {
		return input, err
	}
	if input.pattern == "" || len(input.pattern) > 1024 || strings.ContainsAny(input.pattern, "/\\\x00") {
		return input, fmt.Errorf("Rexy glob requires a basename pattern")
	}
	if _, err := path.Match(input.pattern, ""); err != nil {
		return input, fmt.Errorf("invalid Rexy glob pattern: %w", err)
	}
	return input, nil
}

func globWorkflowFiles(ctx context.Context, authority workflowNativeAuthority, identity providerexecution.RequestIdentity, root *securefs.Root, call workflowCall, authorize func(context.Context, string) error) (workflowNativeResult, error) {
	input, err := parseWorkflowGlob(call)
	if err != nil {
		return workflowNativeResult{}, err
	}
	if err := authorize(ctx, input.directory); err != nil {
		return workflowNativeResult{}, err
	}
	return runAdmittedNative(ctx, authority, identity, call, func(ctx context.Context) (string, bool, error) {
		search := workflowGlobSearch{root: root, authorize: authorize, pattern: input.pattern, matches: []string{}}
		err := search.visit(ctx, input.directory)
		truncated := errors.Is(err, securefs.ErrLimitExceeded)
		if err != nil && !errors.Is(err, securefs.ErrLimitExceeded) {
			return "", false, err
		}
		slices.Sort(search.matches)
		data, err := json.Marshal(search.matches)
		return string(data), truncated, err
	})
}

type workflowGlobSearch struct {
	root        *securefs.Root
	authorize   func(context.Context, string) error
	pattern     string
	matches     []string
	outputBytes int
}

func (s *workflowGlobSearch) visit(ctx context.Context, directory string) error {
	return walkWorkflowFiles(ctx, s.root, directory, s.authorize, func(child string) error {
		matched, err := path.Match(s.pattern, path.Base(child))
		if err != nil || !matched {
			return err
		}
		return s.addMatch(child)
	})
}

func (s *workflowGlobSearch) addMatch(file string) error {
	encoded, err := json.Marshal(file)
	if err != nil {
		return err
	}
	// Account for JSON escaping, separators, and the surrounding array.
	if len(s.matches) == workflowGlobMatches || s.outputBytes+len(encoded)+3 > workflowReadLimit {
		return securefs.ErrLimitExceeded
	}
	s.outputBytes += len(encoded) + 1
	s.matches = append(s.matches, file)
	return nil
}
