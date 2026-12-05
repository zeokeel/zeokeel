// Go-only: the skill body is embedded from the DSH npm package
// (`@deepseek-ai/dsh-plugin-recommendations/skills/official-plugins.md`),
// which cannot be read from disk at run time in a Go build.

package pluginrecommendations

import _ "embed"

// policyContent is the skill's Markdown body.
//
//go:embed official_plugins.md
var policyContent string

// PolicyContent is the skill policy shipped with this package.
func PolicyContent() (string, error) { return policyContent, nil }
