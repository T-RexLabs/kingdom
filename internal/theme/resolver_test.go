package theme

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"

	themecontract "kingdom/contracts/theme"
)

// DefaultID is the app's default theme (web/src/theme/contract.ts), the base most tests build on.
const DefaultID = "nautilus"

// builtinVersion is the version every built-in theme ships at; content changes to any built-in move them all together.
const builtinVersion = "1.2.0"

func resolverForTest(t *testing.T) *Resolver {
	t.Helper()
	r, err := NewResolver()
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func draftForTest() map[string]any {
	return draftOnBase(DefaultID)
}

// draftOnBase builds on a named built-in, for tests that depend on that base's colors or assets.
func draftOnBase(id string) map[string]any {
	return map[string]any{"schemaVersion": 1, "resolverVersion": 1, "id": "custom", "version": "1.0.0", "name": "Custom", "base": map[string]any{"id": id, "version": builtinVersion}}
}
func rawForTest(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func TestBuiltinsAndInheritedThemeAreComplete(t *testing.T) {
	r := resolverForTest(t)
	if len(r.Builtins()) != 5 {
		t.Fatal("expected all five themes")
	}
	for _, p := range r.Builtins() {
		t.Run(p.Manifest.ID, func(t *testing.T) {
			if len(p.Manifest.Identities) != 14 {
				t.Fatal("role catalog incomplete")
			}
			if p.Manifest.Base != nil {
				t.Fatal("built-in must be independent")
			}
			if _, err := r.Resolve(rawForTest(t, p.Manifest), p.Assets); err != nil {
				t.Fatal(err)
			}
		})
	}
	p, err := r.Resolve(rawForTest(t, draftForTest()), nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Manifest.Icons["role.builder"] == "" || p.Manifest.Typography.Body == "" {
		t.Fatal("inheritance incomplete")
	}
	raw, err := themecontract.Files.ReadFile("fixtures/harbor-workshop.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Resolve(raw, nil); err != nil {
		t.Fatal(err)
	}
}

func TestAgentVoiceIsOptionalNormalizedAndNeverInheritedFromVisualBase(t *testing.T) {
	r := resolverForTest(t)
	withVoice := draftForTest()
	withVoice["agentVoice"] = "  Keep your language calm and concise.  "
	pkg, err := r.Resolve(rawForTest(t, withVoice), nil)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Manifest.AgentVoice != "Keep your language calm and concise." {
		t.Fatalf("expected normalized authored voice, got %q", pkg.Manifest.AgentVoice)
	}
	withoutVoice, err := r.Resolve(rawForTest(t, draftForTest()), nil)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.ResolvedDigest == withoutVoice.ResolvedDigest {
		t.Fatal("agent voice must be part of theme revision identity")
	}

	base := cloneManifest(r.builtins[DefaultID].Manifest)
	base.AgentVoice = "base voice must not be inherited"
	resolved := mergeManifest(base, Manifest{ID: "custom", Version: "1.0.0", Name: "Custom", AgentVoice: ""})
	if resolved.AgentVoice != "" {
		t.Fatalf("custom visual theme inherited base voice %q", resolved.AgentVoice)
	}

	whitespace := draftForTest()
	whitespace["agentVoice"] = " \n\t "
	if _, err := r.Resolve(rawForTest(t, whitespace), nil); err == nil {
		t.Fatal("whitespace-only agent voice should be rejected")
	}
	tooLong := draftForTest()
	tooLong["agentVoice"] = strings.Repeat("x", 2001)
	if _, err := r.Resolve(rawForTest(t, tooLong), nil); err == nil {
		t.Fatal("agent voice above the supported character limit should be rejected")
	}
}

func TestThemeInputBoundaries(t *testing.T) {
	r := resolverForTest(t)
	tests := map[string]func(map[string]any){
		"voice":   func(m map[string]any) { m["voice"] = "pirate" },
		"runtime": func(m map[string]any) { m["runtime"] = map[string]any{"model": "anything"} },
		"css":     func(m map[string]any) { m["css"] = "body {}" },
		"unknown token": func(m map[string]any) {
			m["times"] = map[string]any{"day": map[string]any{"tokens": map[string]string{"gold": "#112233"}}}
		},
		"unknown time": func(m map[string]any) { m["times"] = map[string]any{"noon": map[string]any{"colorScheme": "light"}} },
		"unknown role": func(m map[string]any) { m["identities"] = map[string]any{"king": map[string]string{"name": "King"}} },
		"second icon source": func(m map[string]any) {
			m["identities"] = map[string]any{"builder": map[string]string{"icon": "lucide:hammer"}}
		},
		"unknown icon":    func(m map[string]any) { m["icons"] = map[string]string{"role.builder": "lucide:not-a-real-symbol"} },
		"unknown font":    func(m map[string]any) { m["typography"] = map[string]string{"body": "bundled:remote-font"} },
		"missing base":    func(m map[string]any) { m["base"] = map[string]string{"id": DefaultID, "version": "99.0.0"} },
		"incomplete root": func(m map[string]any) { delete(m, "base") },
		"empty name":      func(m map[string]any) { m["name"] = "   " },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			m := draftForTest()
			mutate(m)
			_, err := r.Resolve(rawForTest(t, m), nil)
			var validation *ValidationError
			if !errors.As(err, &validation) {
				t.Fatalf("expected validation error, got %v", err)
			}
		})
	}
	for _, raw := range [][]byte{[]byte(`{"schemaVersion":1,"schemaVersion":2}`), []byte(`{} {}`), []byte{'{', '"', 'x', '"', ':', '"', 0xff, '"', '}'}} {
		if _, err := r.Resolve(raw, nil); err == nil {
			t.Fatal("ambiguous/invalid JSON accepted")
		}
	}
}
func TestPaletteKeepsExplicitOverridesAndResolvedIdentity(t *testing.T) {
	r := resolverForTest(t)
	m := draftForTest()
	m["times"] = map[string]any{"day": map[string]any{"palette": map[string]string{"accent": "#65bac5"}, "tokens": map[string]string{"chart.grid": "#182f32"}}}
	p, err := r.Resolve(rawForTest(t, m), nil)
	if err != nil {
		t.Fatal(err)
	}
	if day := p.Manifest.Times["day"].Tokens; day["accent.base"] != "#65bac5" || day["chart.grid"] != "#182f32" {
		t.Fatal("wrong override order")
	}
	flattened, err := r.Resolve(rawForTest(t, p.Manifest), p.Assets)
	if err != nil {
		t.Fatal(err)
	}
	if flattened.ResolvedDigest != p.ResolvedDigest {
		t.Fatal("flattening changed revision identity")
	}
	spaced := append([]byte("\n  "), rawForTest(t, m)...)
	other, err := r.Resolve(spaced, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.SourceDigest == other.SourceDigest || p.ResolvedDigest != other.ResolvedDigest {
		t.Fatal("source and resolved identity conflated")
	}
	// Returned data is not a mutable reference into the built-in registry.
	p.Manifest.Icons["role.builder"] = "lucide:circle"
	next, err := r.Resolve(rawForTest(t, draftForTest()), nil)
	if err != nil {
		t.Fatal(err)
	}
	if next.Manifest.Icons["role.builder"] == "lucide:circle" {
		t.Fatal("mutable built-in leaked")
	}
}

const safeSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M2 3 L20 21" fill="none" stroke="currentColor" stroke-width="2"/></svg>`

func assetDraft(path string) map[string]any {
	m := draftForTest()
	m["assets"] = map[string]any{"tool": Asset{Path: path, MediaType: "image/svg+xml"}}
	m["icons"] = map[string]string{"role.builder": "asset:tool"}
	return m
}
func TestAssetReferencesAndDigestIgnoreIncidentalPaths(t *testing.T) {
	r := resolverForTest(t)
	m := assetDraft("assets/tool.svg")
	p, err := r.Resolve(rawForTest(t, m), map[string][]byte{"assets/tool.svg": []byte(safeSVG)})
	if err != nil {
		t.Fatal(err)
	}
	moved, err := r.Resolve(rawForTest(t, assetDraft("assets/another-name.svg")), map[string][]byte{"assets/another-name.svg": []byte(safeSVG)})
	if err != nil {
		t.Fatal(err)
	}
	if p.ResolvedDigest != moved.ResolvedDigest || p.SourceDigest == moved.SourceDigest {
		t.Fatal("digest depends on archive path")
	}
	for _, files := range []map[string][]byte{nil, {"assets/tool.svg": []byte(safeSVG), "secret": []byte("no")}, {"assets/tool.svg": bytes.Repeat([]byte("x"), MaxAssetBytes+1)}} {
		if _, err := r.Resolve(rawForTest(t, m), files); err == nil {
			t.Fatal("invalid asset set accepted")
		}
	}
	for _, svg := range []string{`<svg viewBox="0 0 24 24" onload="alert(1)"/>`, `<svg viewBox="0 0 24 24"><script>alert(1)</script></svg>`, `<svg viewBox="0 0 24 24"><use href="https://example.com/x"/></svg>`, `<!DOCTYPE svg [<!ENTITY x SYSTEM "file:///etc/passwd">]><svg viewBox="0 0 24 24">&x;</svg>`, `<svg viewBox="0 0 24 24"><path d="M0 0" fill="url(https://example.com)"/></svg>`, `<svg viewBox="0 0 24 24"><foreignObject/></svg>`, `<svg viewBox="0 0 24 24"><path style="fill:red"/></svg>`} {
		if _, err := r.Resolve(rawForTest(t, m), map[string][]byte{"assets/tool.svg": []byte(svg)}); err == nil {
			t.Fatalf("unsafe SVG accepted: %s", svg)
		}
	}
}

// builtinTokenChoices are the only built-in tokens that differ from their palette's derivation, each a deliberate
// choice: Workstation 98's pale fields inside its window chrome by day and dusk, and for Nautilus the homepage's
// text selection (its accent on its paper) and the near-black ink on its brass button at every time.
var builtinTokenChoices = map[string]map[string]map[string]string{
	"workstation-98": {"day": {"surface.inset": "#fffaf0"}, "dusk": {"surface.inset": "#f4fbfb"}},
	"nautilus": {
		"day":   {"selection.background": "#23616a", "selection.foreground": "#fbf7ee", "action.foreground": "#0b1c20", "action.border": "#0b1c20"},
		"dusk":  {"selection.background": "#8c4a2c", "selection.foreground": "#f9f1e6", "action.foreground": "#0b1c20", "action.border": "#0b1c20"},
		"night": {"selection.background": "#8ccaca", "selection.foreground": "#15292e", "action.foreground": "#0b1c20", "action.border": "#0b1c20"},
	},
}

func TestBuiltinTokensMatchCanonicalPaletteResolver(t *testing.T) {
	r := resolverForTest(t)
	for _, p := range r.Builtins() {
		for _, time := range Times {
			colors, choices := p.Manifest.Times[time], builtinTokenChoices[p.Manifest.ID][time]
			for key, expected := range derivePalette(colors.Palette) {
				if choice, ok := choices[key]; ok {
					expected = choice
				}
				if colors.Tokens[key] != expected {
					t.Errorf("%s %s token %s = %s, want %s", p.Manifest.ID, time, key, colors.Tokens[key], expected)
				}
			}
		}
	}
}

// Every built-in is a light theme by day and a dark one at night, with three distinct palettes and none of them
// below the contrast Kingdom advises.
func TestBuiltinsColorEachTimeOfDay(t *testing.T) {
	r := resolverForTest(t)
	for _, p := range r.Builtins() {
		times := p.Manifest.Times
		if times["day"].ColorScheme != "light" || times["night"].ColorScheme != "dark" {
			t.Errorf("%s: day is %s and night is %s, want light and dark", p.Manifest.ID, times["day"].ColorScheme, times["night"].ColorScheme)
		}
		if reflect.DeepEqual(times["day"].Palette, times["dusk"].Palette) || reflect.DeepEqual(times["dusk"].Palette, times["night"].Palette) {
			t.Errorf("%s: each time needs its own palette", p.Manifest.ID)
		}
		if len(p.Warnings) > 0 {
			t.Errorf("%s: contrast advice %+v", p.Manifest.ID, p.Warnings)
		}
	}
}

func TestTimesLeftOutLookTheSameAsDay(t *testing.T) {
	r := resolverForTest(t)
	nautilus, ok := r.builtins["nautilus"]
	if !ok {
		t.Fatal("Nautilus builtin missing")
	}
	m := cloneManifest(nautilus.Manifest)
	m.ID = "day-only"
	m.Times = map[string]Colors{"day": m.Times["day"]}
	p, err := r.Resolve(rawForTest(t, m), nautilus.Assets)
	if err != nil {
		t.Fatal(err)
	}
	for _, time := range Times {
		if !reflect.DeepEqual(p.Manifest.Times[time], nautilus.Manifest.Times["day"]) {
			t.Errorf("%s = %+v, want a copy of day", time, p.Manifest.Times[time])
		}
	}
}

func TestContrastAdviceNamesOnlyTheTimesAThemeHas(t *testing.T) {
	r := resolverForTest(t)
	nautilus := r.builtins["nautilus"]
	m := cloneManifest(nautilus.Manifest)
	m.ID = "pale-day"
	day := m.Times["day"]
	day.Tokens["text.primary"] = day.Tokens["canvas"]
	m.Times = map[string]Colors{"day": day}
	p, err := r.Resolve(rawForTest(t, m), nautilus.Assets)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Warnings) == 0 {
		t.Fatal("unreadable text should be advised")
	}
	for _, w := range p.Warnings {
		if !strings.HasPrefix(w.Path, "/times/day/") {
			t.Errorf("advice for a time the theme doesn't have: %s", w.Path)
		}
	}
}

func TestPaletteChangeInOneTimeKeepsTheOthers(t *testing.T) {
	r := resolverForTest(t)
	base := r.builtins["nautilus"].Manifest
	m := draftOnBase("nautilus")
	m["times"] = map[string]any{"night": map[string]any{"palette": map[string]string{"canvas": "#000000"}}}
	p, err := r.Resolve(rawForTest(t, m), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Manifest.Times["night"].Tokens["canvas"]; got != "#000000" {
		t.Errorf("night canvas = %s, want the new palette's", got)
	}
	for _, time := range []string{"day", "dusk"} {
		if !reflect.DeepEqual(p.Manifest.Times[time], base.Times[time]) {
			t.Errorf("%s changed with night's palette", time)
		}
	}
}

func TestThemeContrastIsAdvisoryThroughoutPublication(t *testing.T) {
	s, _ := storeForTest(t)
	// Near-black on Obsidian Court's dark canvas is unreadable.
	draft := draftOnBase("obsidian-court")
	draft["times"] = map[string]any{"night": map[string]any{"palette": map[string]string{"accent": "#0d1110"}, "tokens": map[string]string{"text.primary": "#0d1110"}}}
	source := rawForTest(t, draft)
	preview, err := s.resolver.Resolve(source, nil)
	if err != nil {
		t.Fatalf("contrast must not prevent preview: %v", err)
	}
	assertWarnings := func(p Package) {
		t.Helper()
		var response struct {
			Warnings []Diagnostic `json:"warnings"`
		}
		if err := json.Unmarshal(rawForTest(t, p), &response); err != nil {
			t.Fatal(err)
		}
		if len(response.Warnings) == 0 {
			t.Fatal("low contrast should produce advisory warnings")
		}
		for _, warning := range response.Warnings {
			if warning.Code != "contrast" || !strings.HasPrefix(warning.Path, "/times/night/tokens/") || warning.Message == "" {
				t.Fatalf("unexpected warning: %#v", warning)
			}
		}
		if night := p.Manifest.Times["night"].Tokens; night["text.primary"] != "#0d1110" || night["accent.base"] != "#0d1110" {
			t.Fatal("contrast warning changed authored colors")
		}
	}
	assertWarnings(preview)
	saved, err := s.SaveSource(source, nil, "")
	if err != nil {
		t.Fatalf("contrast must not prevent saving: %v", err)
	}
	published, err := s.Publish(saved.Manifest, saved.Assets)
	if err != nil {
		t.Fatalf("contrast must not prevent publication: %v", err)
	}
	assertWarnings(published)
	restored, err := s.ReadRevision("custom", published.ResolvedDigest)
	if err != nil {
		t.Fatal(err)
	}
	assertWarnings(restored)
	if restored.ResolvedDigest != preview.ResolvedDigest {
		t.Fatal("advisory warnings changed revision identity")
	}
}

// Nautilus is the homepage in fair weather at each time of day: its paper, its ink for text and links, and its brass.
func TestNautilusFollowsTheHomepageThroughTheDay(t *testing.T) {
	nautilus, ok := resolverForTest(t).builtins["nautilus"]
	if !ok {
		t.Fatal("Nautilus builtin missing")
	}
	brass := map[string]string{"action": "#e3ac42", "ornament": "#b8924a"}
	for time, want := range map[string]Colors{
		"day":   {ColorScheme: "light", Palette: map[string]string{"canvas": "#f4f0e5", "surface": "#fbf7ee", "text": "#213f43", "accent": "#213f43"}},
		"dusk":  {ColorScheme: "light", Palette: map[string]string{"canvas": "#f2e7d8", "surface": "#f9f1e6", "text": "#3a2b33", "accent": "#3a2b33"}},
		"night": {ColorScheme: "dark", Palette: map[string]string{"canvas": "#0f2125", "surface": "#15292e", "text": "#ece6d6", "accent": "#ece6d6"}},
	} {
		maps.Copy(want.Palette, brass)
		got := nautilus.Manifest.Times[time]
		if got.ColorScheme != want.ColorScheme || !reflect.DeepEqual(got.Palette, want.Palette) {
			t.Errorf("Nautilus %s = %s %v, want %s %v", time, got.ColorScheme, got.Palette, want.ColorScheme, want.Palette)
		}
	}
}

func TestNautilusArtAndRexieAreLicensed(t *testing.T) {
	for _, p := range resolverForTest(t).Builtins() {
		for id, asset := range p.Manifest.Assets {
			if !strings.HasPrefix(asset.Path, "assets/nautilus/") && !strings.HasPrefix(asset.Path, "assets/brand/") {
				continue
			}
			if asset.License != "CC BY-NC-ND 4.0, T-Rex Labs. See LICENSE-ARTWORK.md." {
				t.Errorf("%s asset %s (%s) license = %q, want the artwork license", p.Manifest.ID, id, asset.Path, asset.License)
			}
		}
	}
}

func TestPaletteActionAndOrnamentCarryThroughAnAccentChange(t *testing.T) {
	r := resolverForTest(t)
	m := draftOnBase("nautilus")
	m["times"] = map[string]any{"day": map[string]any{"palette": map[string]string{"accent": "#7a3b2e"}}}
	p, err := r.Resolve(rawForTest(t, m), nil)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"accent.base": "#7a3b2e", "action.background": "#e3ac42", "ornament": "#b8924a", "accent.subtle": mix("#fbf7ee", "#b8924a", .18)} {
		if got := p.Manifest.Times["day"].Tokens[key]; got != want {
			t.Errorf("%s = %s, want %s: a new accent keeps the base's action and ornament", key, got, want)
		}
	}
}

func TestPaletteWithoutActionOrOrnamentFollowsTheAccent(t *testing.T) {
	tokens := derivePalette(map[string]string{"canvas": "#101215", "surface": "#181b20", "text": "#e8e6e1", "accent": "#d0ad66"})
	for _, key := range []string{"action.background", "action.border"} {
		if tokens[key] != "#d0ad66" {
			t.Errorf("%s = %s, want the accent", key, tokens[key])
		}
	}
	if tokens["action.hover"] != tokens["accent.hover"] || tokens["action.foreground"] != tokens["accent.foreground"] || tokens["accent.subtle"] != mix("#181b20", "#d0ad66", .12) {
		t.Errorf("action and fills drifted from the accent: %+v", tokens)
	}
}

func TestActionContrastIsAdvised(t *testing.T) {
	r := resolverForTest(t)
	m := draftOnBase("nautilus")
	m["times"] = map[string]any{"day": map[string]any{"tokens": map[string]string{"action.foreground": "#e3ac42", "action.border": "#f4f0e5"}}}
	p, err := r.Resolve(rawForTest(t, m), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, w := range p.Warnings {
		found[w.Path] = true
	}
	for _, path := range []string{"/times/day/tokens/action.foreground", "/times/day/tokens/action.border"} {
		if !found[path] {
			t.Errorf("no contrast advice for %s in %+v", path, p.Warnings)
		}
	}
}

func TestOrnamentSetIsEachBuiltinsOwnAndInherited(t *testing.T) {
	r := resolverForTest(t)
	want := map[string]string{"nautilus": "cord", "obsidian-court": "gilt", "astral-council": "stars", "software-lab": "circuit", "workstation-98": "window"}
	for id, set := range want {
		if got := r.builtins[id].Manifest.Surfaces.OrnamentSet; got != set {
			t.Errorf("%s ornament set = %q, want %q", id, got, set)
		}
	}
	inherited, err := r.Resolve(rawForTest(t, draftOnBase("astral-council")), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := inherited.Manifest.Surfaces.OrnamentSet; got != "stars" {
		t.Errorf("a theme built on Astral Council draws %q, want its base's stars", got)
	}
	changed := draftOnBase("astral-council")
	changed["surfaces"] = map[string]any{"ornamentSet": "circuit"}
	p, err := r.Resolve(rawForTest(t, changed), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Manifest.Surfaces.OrnamentSet; got != "circuit" {
		t.Errorf("a theme choosing circuit draws %q", got)
	}
	unknown := draftOnBase("nautilus")
	unknown["surfaces"] = map[string]any{"ornamentSet": "anchors"}
	if _, err := r.Resolve(rawForTest(t, unknown), nil); err == nil {
		t.Error("an ornament set Kingdom doesn't draw was accepted")
	}
}

func TestCompleteThemeWithoutLaterIconSlotsStillResolves(t *testing.T) {
	raw, err := themecontract.Files.ReadFile("builtin/software-lab.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["id"], m["name"] = "custom", "Custom"
	delete(m["icons"].(map[string]any), "nav.tools")
	delete(m["icons"].(map[string]any), "nav.network")
	files := map[string][]byte{}
	for _, asset := range m["assets"].(map[string]any) {
		path := asset.(map[string]any)["path"].(string)
		if files[path], err = themecontract.Files.ReadFile("builtin/" + path); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := resolverForTest(t).Resolve(rawForTest(t, m), files); err != nil {
		t.Fatalf("a complete theme published before the Tools page must still resolve: %v", err)
	}
}
