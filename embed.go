// Package assets embeds the application files that the single
// pocketcontext-sites binary unpacks into its private cache before serving.
package assets

import "embed"

// Assets holds the SQL configuration and built reader.
// Build the reader (ui/dist) before compiling.
//
//go:embed server.json ui/dist
var Assets embed.FS

// Skill is the agent skill template that `pocketcontext-sites skill` installs with this
// computer's absolute paths.
//
//go:embed skills/pocketcontext-sites
var Skill embed.FS
