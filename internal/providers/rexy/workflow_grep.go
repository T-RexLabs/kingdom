package rexy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/securefs"
)

const (
	workflowGrepFileLimit = 256
	workflowGrepFileBytes = 64 << 10
)

type workflowGrepMatch struct {
	Path string `json:"path"`
	Line int    `json:"line"`
}

func workflowGrepOffer() workflowTool {
	return workflowTool{
		Name:        "grep",
		Version:     "1",
		Description: "Find matching path and line numbers in bounded UTF-8 text files under a workspace-relative directory. Use . for the root and a Go regular expression for pattern.",
		Arguments:   json.RawMessage(`{"type":"object","properties":{"directory":{"type":"string"},"pattern":{"type":"string"}},"required":["directory","pattern"],"additionalProperties":false}`),
	}
}

func parseWorkflowGrep(call workflowCall) (string, *regexp.Regexp, error) {
	var directory, pattern string
	fields := map[string]*string{"directory": &directory, "pattern": &pattern}
	if err := decodeWorkflowStrings(call.Proposal.Arguments, fields); err != nil {
		return "", nil, err
	}
	if err := validateWorkflowPath(directory, true); err != nil {
		return "", nil, err
	}
	if pattern == "" || len(pattern) > 1024 || strings.ContainsRune(pattern, '\x00') {
		return "", nil, fmt.Errorf("Rexy grep requires a nonempty bounded regular expression")
	}
	matcher, err := regexp.Compile(pattern)
	if err != nil {
		return "", nil, fmt.Errorf("invalid Rexy grep pattern: %w", err)
	}
	return directory, matcher, nil
}

func grepWorkflowFiles(ctx context.Context, authority workflowNativeAuthority, identity providerexecution.RequestIdentity, root *securefs.Root, call workflowCall, authorize func(context.Context, string) error) (workflowNativeResult, error) {
	directory, matcher, err := parseWorkflowGrep(call)
	if err != nil {
		return workflowNativeResult{}, err
	}
	if err := authorize(ctx, directory); err != nil {
		return workflowNativeResult{}, err
	}
	return runAdmittedNative(ctx, authority, identity, call, func(ctx context.Context) (string, bool, error) {
		search := workflowGrepSearch{root: root, matcher: matcher, matches: []workflowGrepMatch{}}
		err := walkWorkflowFiles(ctx, root, directory, authorize, func(path string) error {
			return search.scanFile(ctx, path)
		})
		if err != nil && !errors.Is(err, securefs.ErrLimitExceeded) {
			return "", false, err
		}
		truncated := search.skippedLargeFile || errors.Is(err, securefs.ErrLimitExceeded)
		data, err := json.Marshal(search.matches)
		return string(data), truncated, err
	})
}

type workflowGrepSearch struct {
	root             *securefs.Root
	matcher          *regexp.Regexp
	matches          []workflowGrepMatch
	files            int
	outputBytes      int
	skippedLargeFile bool
}

func (s *workflowGrepSearch) scanFile(ctx context.Context, path string) error {
	if s.files == workflowGrepFileLimit {
		return securefs.ErrLimitExceeded
	}
	s.files++
	file, err := s.root.OpenRegular(filepath.FromSlash(path))
	if err != nil {
		return err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, workflowGrepFileBytes+1))
	if err != nil {
		return err
	}
	if len(data) > workflowGrepFileBytes {
		s.skippedLargeFile = true
		return nil
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil
	}
	for number := 1; len(data) > 0; number++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var line []byte
		line, data, _ = bytes.Cut(data, []byte{'\n'})
		if s.matcher.Match(bytes.TrimSuffix(line, []byte{'\r'})) {
			if err := s.addMatch(workflowGrepMatch{Path: path, Line: number}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *workflowGrepSearch) addMatch(match workflowGrepMatch) error {
	encoded, err := json.Marshal(match)
	if err != nil {
		return err
	}
	if s.outputBytes+len(encoded)+3 > workflowReadLimit {
		return securefs.ErrLimitExceeded
	}
	s.outputBytes += len(encoded) + 1
	s.matches = append(s.matches, match)
	return nil
}
