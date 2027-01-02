package acp

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
)

// targetRunes bounds a target: it names a call in one line of the event that
// history and SSE read, and the whole input stays in the call's content.
const targetRunes = 120

// ToolTarget names what a call of one of Kingdom's tools acts on, read from
// its complete input: a call's label and summary name it, so it must not
// depend on how much of the input a preview keeps. It is one line of at most
// targetRunes, and empty when the input names nothing.
func ToolTarget(toolName, input string) string {
	return oneLine(target(toolName, input))
}

func target(toolName, input string) string {
	var fields struct {
		Path      string `json:"path"`
		Pattern   string `json:"pattern"`
		Command   string `json:"command"`
		PatchText string `json:"patchText"`
		Title     string `json:"title"`
		Showcase  string `json:"showcase"`
		URL       string `json:"url"`
		Text      string `json:"text"`
		Key       string `json:"key"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		FullPage  bool   `json:"fullPage"`
		Ref       string `json:"ref"`
		Query     string `json:"query"`
	}
	if json.Unmarshal([]byte(input), &fields) != nil {
		return ""
	}
	switch toolName {
	case "read", "write", "edit":
		return strings.TrimSpace(fields.Path)
	case "glob", "grep":
		// The folder is named by its last part: agents pass the workspace's
		// absolute path, and the whole input stays in the call's content.
		pattern, folder := strings.TrimSpace(fields.Pattern), filepath.Base(strings.TrimSpace(fields.Path))
		if pattern != "" && fields.Path != "" && folder != "." && folder != string(filepath.Separator) {
			return pattern + " in " + folder
		}
		return pattern
	case "patch":
		paths := patchPaths(fields.PatchText)
		switch len(paths) {
		case 0:
			return ""
		case 1:
			return paths[0]
		default:
			return fmt.Sprintf("%s and %d more", paths[0], len(paths)-1)
		}
	case "shell":
		return strings.TrimSpace(fields.Command)
	case "websearch":
		return strings.TrimSpace(fields.Query)
	case "showcase_publish":
		// The page itself is no target; its title names it.
		return strings.TrimSpace(fields.Title)
	case "page_open", "run_open":
		if showcase := strings.TrimSpace(fields.Showcase); showcase != "" {
			return "the showcase " + showcase
		}
		// A web address reads as its host and path, without its scheme.
		if address := strings.TrimSpace(fields.URL); address != "" {
			if parsed, err := url.Parse(address); err == nil && parsed.Host != "" {
				return parsed.Host + parsed.RequestURI()
			}
			return address
		}
		if path := strings.TrimSpace(fields.Path); path != "" {
			return path
		}
		return "/"
	case "page_type":
		return fields.Text
	case "page_press":
		return strings.TrimSpace(fields.Key)
	case "page_resize":
		return fmt.Sprintf("%d×%d", fields.Width, fields.Height)
	case "page_screenshot":
		switch {
		case fields.FullPage:
			return "of the full page"
		case strings.TrimSpace(fields.Ref) != "":
			return "of an element"
		}
		return ""
	default:
		return ""
	}
}

// oneLine keeps a target's first line, cut to targetRunes with an ellipsis
// when anything is left out.
func oneLine(value string) string {
	value = strings.TrimSpace(value)
	line, rest, cut := strings.Cut(value, "\n")
	line = strings.TrimSpace(line)
	if runes := []rune(line); len(runes) > targetRunes-1 {
		return string(runes[:targetRunes-1]) + "…"
	}
	if cut && strings.TrimSpace(rest) != "" {
		return line + "…"
	}
	return line
}

var patchHeaders = []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "}

// patchPaths reads a patch's paths from its header lines the way Kingdom's
// plugin reads them for admission: inside an update, a line that starts with a
// space is file content.
func patchPaths(patch string) []string {
	var paths []string
	updating := false
	for line := range strings.SplitSeq(patch, "\n") {
		text := strings.TrimSpace(line)
		i := slices.IndexFunc(patchHeaders, func(header string) bool { return strings.HasPrefix(text, header) })
		if i < 0 || (updating && strings.HasPrefix(line, " ")) {
			continue
		}
		updating = patchHeaders[i] == "*** Update File: " || patchHeaders[i] == "*** Move to: "
		if path := strings.TrimSpace(text[len(patchHeaders[i]):]); path != "" && !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
	return paths
}
