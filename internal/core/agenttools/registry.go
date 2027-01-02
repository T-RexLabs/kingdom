package agenttools

import "slices"

// registry holds every family, in the order the plugin is told about them.
var registry = slices.Concat(fileTools, searchTools, shellTools, showcaseTools, pageTools, runTools)

// All returns every tool Kingdom knows.
func All() []Tool {
	return slices.Clone(registry)
}

// Lookup returns the tool with the exact name.
func Lookup(name string) (Tool, bool) {
	i := slices.IndexFunc(registry, func(tool Tool) bool { return tool.Name == name })
	if i < 0 {
		return Tool{}, false
	}
	return registry[i], true
}
