package adapters

import "embed"

// FS embeds the built-in declarative YAML publisher adapters.
//
//go:embed *.yaml
var FS embed.FS
