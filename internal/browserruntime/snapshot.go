package browserruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/chromedp"
)

// Snapshot returns the page's accessibility tree as indented lines in the
// shape of Playwright's ARIA snapshots:
//
//   - button "Start Run" [ref=e12]
//   - paragraph [ref=e15]: Plain text
//
// A ref names the element's DOM node. It stays valid until the element
// leaves the page, the tab navigates, or a later snapshot no longer names it.
func (t *Tab) Snapshot(ctx context.Context) (string, error) {
	return run(t, ctx, chromedp.Action[string](func(ctx context.Context, target *chromedp.Target) (string, error) {
		tree, err := cdp.Call(ctx, target, accessibility.GetFullAXTree, accessibility.GetFullAXTreeParams{})
		if err != nil {
			return "", fmt.Errorf("read the accessibility tree: %w", err)
		}
		snapshot, refs := renderSnapshot(tree.Nodes)
		t.refs = refs
		return snapshot, nil
	}))
}

// renderSnapshot writes the tree whose root is the first node, and returns
// the refs it names.
func renderSnapshot(nodes []*accessibility.Node) (string, map[cdp.BackendNodeID]bool) {
	s := snapshotter{nodes: make(map[accessibility.NodeID]*accessibility.Node, len(nodes)), refs: map[cdp.BackendNodeID]bool{}}
	if len(nodes) == 0 {
		return "", s.refs
	}
	for _, node := range nodes {
		s.nodes[node.NodeID] = node
	}
	if page, err := url.Parse(property(nodes[0], accessibility.PropertyNameURL)); err == nil && page.Host != "" {
		s.origin = page.Scheme + "://" + page.Host
	}
	var out strings.Builder
	for _, line := range s.render(nodes[0].NodeID) {
		line.write(&out, 0)
	}
	return out.String(), s.refs
}

type snapshotter struct {
	nodes map[accessibility.NodeID]*accessibility.Node
	refs  map[cdp.BackendNodeID]bool
	// origin is the page's scheme and host. Links to it are written
	// relative to it.
	origin string
}

// snapshotLine is one line and the lines nested under it.
type snapshotLine struct {
	text     string
	isText   bool
	children []*snapshotLine
}

func (l *snapshotLine) write(out *strings.Builder, depth int) {
	out.WriteString(strings.Repeat("  ", depth) + l.text + "\n")
	for _, child := range l.children {
		child.write(out, depth+1)
	}
}

// Roles that only group their children: their children take their place.
var passThroughRoles = map[string]bool{
	"RootWebArea": true, "generic": true, "none": true, "presentation": true,
	"LabelText": true, "MenuListPopup": true,
}

// Roles that carry nothing for a reader of the page.
var droppedRoles = map[string]bool{"InlineTextBox": true, "ListMarker": true, "LineBreak": true}

// Roles whose children are the browser's own editor parts.
var editableRoles = map[string]bool{"textbox": true, "searchbox": true}

// render returns the lines of a node: one line with its children, the lines
// of its children when the node only groups them, or none.
func (s *snapshotter) render(id accessibility.NodeID) []*snapshotLine {
	node := s.nodes[id]
	if node == nil {
		return nil
	}
	role := axString(node.Role)
	switch {
	case droppedRoles[role]:
		return nil
	case node.Ignored || passThroughRoles[role]:
		return s.renderChildren(node)
	case role == "StaticText":
		if text := collapse(axString(node.Name)); text != "" {
			return []*snapshotLine{{text: "- text: " + text, isText: true}}
		}
		return nil
	}
	name := collapse(axString(node.Name))
	line := &snapshotLine{text: "- " + role}
	if name != "" {
		line.text += " " + strconv.Quote(name)
	}
	line.text += states(node)
	if node.BackendDOMNodeID != 0 {
		s.refs[node.BackendDOMNodeID] = true
		line.text += fmt.Sprintf(" [ref=e%d]", node.BackendDOMNodeID)
	}
	value := collapse(axString(node.Value))
	if value != "" {
		line.text += ": " + value
	}
	if role == "link" {
		if address := s.relative(property(node, accessibility.PropertyNameURL)); address != "" {
			line.children = append(line.children, &snapshotLine{text: "- /url: " + address})
		}
	}
	if !editableRoles[role] {
		for _, child := range s.renderChildren(node) {
			// A text that repeats the element's name adds nothing.
			if child.isText && child.text == "- text: "+name {
				continue
			}
			line.children = append(line.children, child)
		}
	}
	if len(line.children) == 1 && line.children[0].isText && value == "" {
		line.text += ": " + strings.TrimPrefix(line.children[0].text, "- text: ")
		line.children = nil
	}
	return []*snapshotLine{line}
}

func (s *snapshotter) renderChildren(node *accessibility.Node) []*snapshotLine {
	var lines []*snapshotLine
	for _, child := range node.ChildIDs {
		lines = append(lines, s.render(child)...)
	}
	return lines
}

func (s *snapshotter) relative(address string) string {
	if s.origin != "" {
		if path, ok := strings.CutPrefix(address, s.origin); ok && strings.HasPrefix(path, "/") {
			return path
		}
	}
	return address
}

// states writes the states a reader needs: heading level, and checked,
// selected, expanded, pressed or disabled when they hold.
func states(node *accessibility.Node) string {
	var out strings.Builder
	for _, p := range node.Properties {
		value := axString(p.Value)
		switch p.Name {
		case accessibility.PropertyNameLevel:
			if axString(node.Role) == "heading" {
				out.WriteString(" [level=" + value + "]")
			}
		case accessibility.PropertyNameChecked, accessibility.PropertyNamePressed:
			switch value {
			case "true":
				out.WriteString(" [" + string(p.Name) + "]")
			case "mixed":
				out.WriteString(" [" + string(p.Name) + "=mixed]")
			}
		case accessibility.PropertyNameSelected, accessibility.PropertyNameExpanded, accessibility.PropertyNameDisabled:
			if value == "true" {
				out.WriteString(" [" + string(p.Name) + "]")
			}
		}
	}
	return out.String()
}

func property(node *accessibility.Node, name accessibility.PropertyName) string {
	for _, p := range node.Properties {
		if p.Name == name {
			return axString(p.Value)
		}
	}
	return ""
}

// axString returns a value as text: strings without their JSON quotes, and
// numbers and booleans as written.
func axString(value *accessibility.Value) string {
	if value == nil || len(value.Value) == 0 {
		return ""
	}
	var text string
	if err := json.Unmarshal(value.Value, &text); err == nil {
		return text
	}
	return string(value.Value)
}

func collapse(text string) string { return strings.Join(strings.Fields(text), " ") }
