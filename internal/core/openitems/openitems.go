// Package openitems recognizes the Open Items section of an agent response:
// the things only a person can approve, confirm, or decide. Agents put them
// under one fixed Markdown heading so Kingdom can show them to the Operator
// and keep them out of the text it forwards to other agents.
package openitems

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
)

// MaxLineBytes is the longest line considered as a heading or code fence.
// Longer lines are ordinary text.
const MaxLineBytes = 1024

// Heading returns the level of a Markdown ATX heading line (0 when the line
// is not a heading) and whether its title names the Open Items section.
func Heading(line string) (level int, openItems bool) {
	rest, ok := trimIndent(line)
	if !ok {
		return 0, false
	}
	for level < len(rest) && rest[level] == '#' {
		level++
	}
	if level == 0 || level > 6 {
		return 0, false
	}
	title := rest[level:]
	if title != "" && title[0] != ' ' && title[0] != '\t' && title[0] != '\r' && title[0] != '\n' {
		return 0, false
	}
	title = strings.TrimSpace(title)
	if closing := strings.TrimRight(title, "#"); closing != title && (closing == "" || strings.HasSuffix(closing, " ") || strings.HasSuffix(closing, "\t")) {
		title = strings.TrimSpace(closing)
	}
	title = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(title, ":")))
	return level, openItemsTitle.MatchString(title)
}

// openItemsTitle matches a heading that names the Open Items section, alone
// or with other words, such as "Dependency and Open Item": missing an item a
// person must act on is worse than reading a little extra text as one.
var openItemsTitle = regexp.MustCompile(`(?:^|\W)open items?(?:\W|$)`)

// Fence reports whether the line opens or closes a fenced code block.
func Fence(line string) bool {
	rest, ok := trimIndent(line)
	return ok && (strings.HasPrefix(rest, "```") || strings.HasPrefix(rest, "~~~"))
}

// trimIndent removes up to three leading spaces; four or more make an
// indented code line, which is never a heading or fence.
func trimIndent(line string) (string, bool) {
	for i := 0; i < 4; i++ {
		if i == len(line) || line[i] != ' ' {
			return line[i:], true
		}
	}
	return "", false
}

// Summarized is one item of the Open Items step's answer and the ids of the
// raised items it covers.
type Summarized struct {
	Text   string   `json:"text"`
	Covers []string `json:"covers"`
}

// raisedID matches the id Kingdom gives a raised item: its step and position.
var raisedID = regexp.MustCompile(`^[a-z0-9]+(?:_[a-z0-9]+)*-[1-9][0-9]*$`)

// Summaries splits each of the Open Items step's items into its text and the
// ids it covers, written in brackets at its end. Bracket groups that hold
// anything but ids stay part of the text.
func Summaries(items []string) []Summarized {
	out := make([]Summarized, 0, len(items))
	for _, item := range items {
		body, covers := trailingIDs(item)
		if body != "" {
			out = append(out, Summarized{Text: body, Covers: covers})
		}
	}
	return out
}

// trailingIDs splits the bracket groups of raised-item ids off the end of an
// item, in the order written, whether in one pair or several.
func trailingIDs(item string) (string, []string) {
	body := strings.TrimSpace(item)
	var groups [][]string
	for strings.HasSuffix(body, "]") {
		open := strings.LastIndex(body, "[")
		if open < 0 {
			break
		}
		ids := strings.Split(body[open+1:len(body)-1], ",")
		for i := range ids {
			ids[i] = strings.TrimSpace(ids[i])
		}
		if slices.ContainsFunc(ids, func(id string) bool { return !raisedID.MatchString(id) }) {
			break
		}
		groups = append(groups, ids)
		body = strings.TrimSpace(body[:open])
	}
	var covers []string
	for i := len(groups) - 1; i >= 0; i-- {
		for _, id := range groups[i] {
			if !slices.Contains(covers, id) {
				covers = append(covers, id)
			}
		}
	}
	return body, covers
}

// maxSectionLineBytes bounds how much of one line inside a section is kept.
const maxSectionLineBytes = 64 * 1024

// Collector reads an answer as it streams and keeps only its Open Items
// sections, so a long answer is never held in memory.
type Collector struct {
	partial  []byte
	sections [][]string
	current  []string
	level    int
	inFence  bool
}

// Write consumes the next part of the answer.
func (c *Collector) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			c.partial = append(c.partial, p[:min(len(p), maxSectionLineBytes+1-len(c.partial))]...)
			break
		}
		c.partial = append(c.partial, p[:min(i, maxSectionLineBytes+1-len(c.partial))]...)
		c.line(string(c.partial))
		c.partial = c.partial[:0]
		p = p[i+1:]
	}
	return n, nil
}

// Items returns the items of every Open Items section read so far.
func (c *Collector) Items() []string {
	if len(c.partial) > 0 {
		c.line(string(c.partial))
		c.partial = c.partial[:0]
	}
	c.flush()
	var items []string
	for _, section := range c.sections {
		for _, item := range listItems(section) {
			if !placeholder(item) {
				items = append(items, item)
			}
		}
	}
	return items
}

func (c *Collector) line(line string) {
	line = strings.TrimRight(line, "\r")
	if len(line) <= MaxLineBytes && Fence(line) {
		c.inFence = !c.inFence
	} else if !c.inFence && len(line) <= MaxLineBytes {
		if level, open := Heading(line); level > 0 {
			if open || (c.level > 0 && level <= c.level) {
				c.flush()
				if open {
					c.level = level
				}
				return
			}
			// A deeper heading inside the section separates items.
			line = ""
		}
	}
	if c.level > 0 {
		c.current = append(c.current, line)
	}
}

func (c *Collector) flush() {
	if c.level > 0 {
		c.sections = append(c.sections, c.current)
	}
	c.current, c.level = nil, 0
}

// listItems splits a section into its top-level list items, or returns its
// text as one item when it has no list. Nested lists stay inside their item.
func listItems(lines []string) []string {
	var items, current []string
	flush := func() {
		if text := strings.TrimSpace(strings.Join(current, "\n")); text != "" {
			items = append(items, text)
		}
		current = nil
	}
	top := -1
	for _, line := range lines {
		if rest, indent, ok := listMarker(line); ok && (top < 0 || indent <= top) {
			flush()
			top = indent
			current = append(current, rest)
			continue
		}
		if top >= 0 {
			current = append(current, strings.TrimRight(line, " \t"))
		} else {
			current = append(current, strings.TrimSpace(line))
		}
	}
	flush()
	return items
}

// listMarker returns the text after a list marker and the marker's indent.
func listMarker(line string) (string, int, bool) {
	rest, ok := trimIndent(line)
	if !ok || rest == "" {
		return "", 0, false
	}
	indent := len(line) - len(rest)
	if rest[0] == '-' || rest[0] == '*' || rest[0] == '+' {
		if len(rest) > 1 && (rest[1] == ' ' || rest[1] == '\t') {
			return strings.TrimSpace(rest[2:]), indent, true
		}
		return "", 0, false
	}
	digits := 0
	for digits < len(rest) && digits < 9 && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	if digits > 0 && digits+1 < len(rest) && (rest[digits] == '.' || rest[digits] == ')') && (rest[digits+1] == ' ' || rest[digits+1] == '\t') {
		return strings.TrimSpace(rest[digits+2:]), indent, true
	}
	return "", 0, false
}

// placeholderItem matches what agents write under the heading when nothing
// needs a person.
var placeholderItem = regexp.MustCompile(`^(?:none|n/?a|nothing)(?:\s+(?:identified|noted|required|raised|at this time|so far))?$|^no (?:open )?items?(?:\s.*)?$`)

func placeholder(item string) bool {
	return placeholderItem.MatchString(strings.ToLower(strings.Trim(item, " .!*_")))
}
