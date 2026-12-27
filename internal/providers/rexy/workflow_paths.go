package rexy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Every listed field is required. Reject duplicates, nulls and alternate
// spellings before durable admission, so execution and evidence agree.
func decodeWorkflowStrings(raw json.RawMessage, fields map[string]*string) error {
	if !utf8.Valid(raw) {
		return fmt.Errorf("Rexy tool arguments must be UTF-8")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return fmt.Errorf("Rexy tool arguments must be an object")
	}
	seen := make(map[string]bool, len(fields))
	for decoder.More() {
		key, err := decoder.Token()
		name, ok := key.(string)
		field := fields[name]
		if err != nil || !ok || field == nil || seen[name] {
			return fmt.Errorf("Rexy tool arguments contain an unknown or duplicate field")
		}
		var value *string
		if err := decoder.Decode(&value); err != nil || value == nil {
			return fmt.Errorf("Rexy tool argument %q must be a string", name)
		}
		*field = *value
		seen[name] = true
	}
	end, err := decoder.Token()
	if err != nil || end != json.Delim('}') || len(seen) != len(fields) {
		return fmt.Errorf("Rexy tool arguments must contain all required fields")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return fmt.Errorf("Rexy tool arguments must contain exactly one object")
	}
	return nil
}

func validateWorkflowPath(path string, allowRoot bool) error {
	if path == "." && allowRoot {
		return nil
	}
	if !fs.ValidPath(path) || path == "." || strings.ContainsAny(path, "\\:\x00") || !filepath.IsLocal(filepath.FromSlash(path)) {
		return fmt.Errorf("Rexy tool requires a workspace-relative path")
	}
	for _, component := range strings.Split(path, "/") {
		// Windows may ignore trailing dots or spaces when looking up a name.
		name := strings.TrimRight(component, ". ")
		if name == "" || strings.EqualFold(name, ".kingdom") || strings.EqualFold(name, ".git") {
			return fmt.Errorf("Rexy tool cannot access protected or ambiguous paths")
		}
	}
	return nil
}
