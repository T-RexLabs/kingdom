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

// providerConfigKeys decide which models OpenCode offers. Kingdom's server
// takes only these from the user's own OpenCode configuration; logins stay in
// OpenCode's database, and everything else, such as plugins, MCP servers and
// instructions, belongs to the user's own sessions.
var providerConfigKeys = []string{"provider", "providers", "enabled_providers", "disabled_providers"}

const providerPolicyAction = "provider.use"

var configFileReference = regexp.MustCompile(`\{file:([^}]+)\}`)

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
// Objects merge key by key with the later source winning, which matches
// OpenCode except for one provider split over several sources with
// conflicting lists.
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
				merged[key] = mergeConfigValue(merged[key], rebaseFileReferences(value, source.directory))
			}
		}
		statements, _ := config["policies"].([]any)
		for _, statement := range statements {
			if fields, ok := statement.(map[string]any); ok && fields["action"] == providerPolicyAction {
				policies = append(policies, rebaseFileReferences(statement, source.directory))
			}
		}
	}
	if policies != nil {
		merged["policies"] = policies
	}
	result := make(map[string]json.RawMessage, len(merged))
	for key, value := range merged {
		encoded, err := json.Marshal(value)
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

// rebaseFileReferences makes relative {file:} references absolute against the
// folder of the file they came from, since inline text resolves them elsewhere.
func rebaseFileReferences(value any, directory string) any {
	if directory == "" {
		return value
	}
	switch value := value.(type) {
	case string:
		return configFileReference.ReplaceAllStringFunc(value, func(token string) string {
			path := configFileReference.FindStringSubmatch(token)[1]
			if filepath.IsAbs(path) || strings.HasPrefix(path, "~/") {
				return token
			}
			return "{file:" + filepath.Join(directory, path) + "}"
		})
	case map[string]any:
		for key, item := range value {
			value[key] = rebaseFileReferences(item, directory)
		}
	case []any:
		for i, item := range value {
			value[i] = rebaseFileReferences(item, directory)
		}
	}
	return value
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
