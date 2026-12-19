package ratingpacks

import "embed"

// FS embeds the built-in clean-room starter rating packs.
//
//go:embed *.yaml
var FS embed.FS
