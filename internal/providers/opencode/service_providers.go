package opencode

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tailscale/hujson"
)

// The provider definitions and provider.use rules decide which models
// OpenCode offers. Kingdom's server takes only these from the user's own
// OpenCode configuration; logins stay in OpenCode's database, and everything
// else, such as plugins, MCP servers and instructions, belongs to the user's
// own sessions.
var providerConfigKeys = []string{"provider", "providers"}

const providerPolicyAction = "provider.use"

// configFileReference matches {file:path}, where the path may name {env:} values.
var (
	configFileReference = regexp.MustCompile(`\{file:((?:\{env:[^}]*\}|[^{}])+)\}`)
	configEnvReference  = regexp.MustCompile(`\{env:([^}]+)\}`)
)

type userConfigSource struct {
	name string
	// directory resolves relative {file:} references; empty for inline text,
	// which keeps OpenCode's own resolution.
	directory string
	text      []byte
}

// userProviderConfig collects the provider settings of every configuration
// the user's OpenCode reads, in OpenCode's order: the global folder's
// opencode.json and opencode.jsonc, the OPENCODE_CONFIG file, then inline
// text. Sources are combined in memory, so no credential is copied to disk.
// Provider definitions merge key by key with the later source winning, and
// every source's provider.use rules are kept in order, as OpenCode does.
func userProviderConfig(env []string, workDir string) (map[string]json.RawMessage, error) {
	sources, err := userConfigSources(env, workDir)
	if err != nil {
		return nil, err
	}
	merged := map[string]any{}
	var policies []any
	for _, source := range sources {
		config, ok := parseUserConfig(source)
		if !ok {
			continue
		}
		for _, key := range providerConfigKeys {
			if value, found := config[key]; found {
				merged[key] = mergeConfigValue(merged[key], rebaseFileReferences(value, source.directory, env))
			}
		}
		policies = append(policies, providerPolicies(config)...)
	}
	if policies != nil {
		merged["policies"] = policies
	}
	result := make(map[string]json.RawMessage, len(merged))
	for key, value := range merged {
		encoded, err := encodeConfigJSON(value)
		if err != nil {
			return nil, err
		}
		result[key] = encoded
	}
	return result, nil
}

func userConfigSources(env []string, workDir string) ([]userConfigSource, error) {
	directory, err := openCodeConfigDirectory(env, workDir)
	if err != nil {
		return nil, err
	}
	files := []string{filepath.Join(directory, "opencode.json"), filepath.Join(directory, "opencode.jsonc")}
	if explicit := serviceEnvValue(env, "OPENCODE_CONFIG"); explicit != "" {
		files = append(files, resolveOpenCodeServicePath(workDir, explicit, env))
	}
	var sources []userConfigSource
	for _, path := range files {
		text, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			slog.Warn("OpenCode configuration skipped", "path", path, "error", err)
			continue
		}
		sources = append(sources, userConfigSource{name: path, directory: filepath.Dir(path), text: text})
	}
	if inline := serviceEnvValue(env, "OPENCODE_CONFIG_CONTENT"); strings.TrimSpace(inline) != "" {
		sources = append(sources, userConfigSource{name: "OPENCODE_CONFIG_CONTENT", text: []byte(inline)})
	}
	return sources, nil
}

// parseUserConfig reads a source as OpenCode does, which ignores one that is
// not a JSONC object. The warning names the source, never its contents.
func parseUserConfig(source userConfigSource) (map[string]any, bool) {
	standard, err := hujson.Standardize(source.text)
	var config map[string]any
	if err == nil {
		decoder := json.NewDecoder(bytes.NewReader(standard))
		decoder.UseNumber()
		err = decoder.Decode(&config)
	}
	if err != nil || config == nil {
		slog.Warn("OpenCode configuration skipped: it is not a valid JSONC object", "source", source.name)
		return nil, false
	}
	return config, true
}

// providerPolicies are one source's provider.use rules in OpenCode's order
// (normalizePolicies in config/normalize.ts): its provider lists, then its
// experimental and its own policies.
func providerPolicies(config map[string]any) []any {
	rule := func(resource, effect string) any {
		return map[string]any{"action": providerPolicyAction, "resource": legacyProviderID(resource), "effect": effect}
	}
	var rules []any
	if list, present := config["enabled_providers"]; present {
		// An empty list allows no provider; a list without one valid name is ignored.
		values, isList := list.([]any)
		names := providerNames(values)
		if isList && (len(values) == 0 || len(names) > 0) {
			rules = append(rules, rule("*", "deny"))
			for _, name := range names {
				rules = append(rules, rule(name, "allow"))
			}
		}
	}
	disabled, _ := config["disabled_providers"].([]any)
	for _, name := range providerNames(disabled) {
		rules = append(rules, rule(name, "deny"))
	}
	experimental, _ := config["experimental"].(map[string]any)
	for _, list := range []any{experimental["policies"], config["policies"]} {
		statements, _ := list.([]any)
		for _, statement := range statements {
			if fields, ok := statement.(map[string]any); ok && fields["action"] == providerPolicyAction {
				rules = append(rules, statement)
			}
		}
	}
	return rules
}

func providerNames(values []any) []string {
	var names []string
	for _, value := range values {
		if name, ok := value.(string); ok {
			names = append(names, name)
		}
	}
	return names
}

// legacyProviderID follows OpenCode's renaming of V1 provider IDs in provider
// lists (providerID in v1/config/migrate.ts).
func legacyProviderID(id string) string {
	switch id {
	case "azure-cognitive-services":
		return "azure"
	case "google-vertex-anthropic":
		return "google-vertex"
	}
	return id
}

// rebaseFileReferences resolves {file:} paths against the folder of the file
// they came from, since inline text resolves them elsewhere. OpenCode replaces
// {env:} first, from the same environment, and resolves the path as
// path.resolve does; a path from the home folder stays for it to expand.
func rebaseFileReferences(value any, directory string, env []string) any {
	if directory == "" {
		return value
	}
	switch value := value.(type) {
	case string:
		return configFileReference.ReplaceAllStringFunc(value, func(token string) string {
			path := configEnvReference.ReplaceAllStringFunc(configFileReference.FindStringSubmatch(token)[1], func(reference string) string {
				return serviceEnvValue(env, configEnvReference.FindStringSubmatch(reference)[1])
			})
			if strings.HasPrefix(path, "~/") {
				return "{file:" + path + "}"
			}
			return "{file:" + resolveOpenCodeServicePath(directory, path, env) + "}"
		})
	case map[string]any:
		for key, item := range value {
			value[key] = rebaseFileReferences(item, directory, env)
		}
	case []any:
		for i, item := range value {
			value[i] = rebaseFileReferences(item, directory, env)
		}
	}
	return value
}

// encodeConfigJSON leaves characters such as & unescaped: OpenCode reads
// {file:} paths from the raw text before it parses the JSON.
func encodeConfigJSON(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

func mergeConfigValue(base, overlay any) any {
	fields, ok := overlay.(map[string]any)
	if !ok {
		return overlay
	}
	merged, ok := base.(map[string]any)
	if !ok {
		merged = map[string]any{}
	}
	for key, value := range fields {
		merged[key] = mergeConfigValue(merged[key], value)
	}
	return merged
}
