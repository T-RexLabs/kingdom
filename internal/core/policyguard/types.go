package policyguard

type NetworkPolicy struct {
	Version      string                     `yaml:"version"`
	PolicyID     string                     `yaml:"policy_id"`
	Mode         string                     `yaml:"mode"`
	Notes        []string                   `yaml:"notes"`
	GlobalDenies NetworkGlobalDenies        `yaml:"global_denies"`
	Roles        map[string]NetworkRoleRule `yaml:"roles"`
}

type NetworkGlobalDenies struct {
	CIDRBlocks []string `yaml:"cidr_blocks"`
	Hostnames  []string `yaml:"hostnames"`
}

type NetworkRoleRule struct {
	DefaultAllowedDomains []string            `yaml:"default_allowed_domains"`
	NodeClassOverrides    map[string][]string `yaml:"node_class_overrides"`
}
