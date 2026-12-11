// Package schemacontract embeds Kingdom's JSON Schemas, so kd validates with
// the schemas it was built with and never reads them from disk.
package schemacontract

import "embed"

// Files holds every *.schema.json file in this folder.
//
//go:embed *.schema.json
var Files embed.FS
