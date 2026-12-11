// Package policies embeds the default policies that kd init writes into a
// project's Kingdom home, where the operator may then edit them.
package policies

import "embed"

// Defaults holds every *.yaml file in this folder.
//
//go:embed *.yaml
var Defaults embed.FS
