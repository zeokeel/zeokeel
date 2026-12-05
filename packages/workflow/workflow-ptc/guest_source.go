// Package embedded asset: DSH's published workflow guest module
// (`@deepseek-ai/dsh-workflow-ptc@0.2.3-alpha.3` `lib/index.js`
// `WORKFLOW_GUEST_SOURCE`), byte-identical, run by the PTC Node runtime
// (PORTING §7). DSH generates it from src/**; the guest-side VM helpers are
// therefore the JS artifact rather than a Go re-implementation.

package workflowptc

import _ "embed"

// guestSource is the self-contained ESM guest module.
//
//go:embed guest-source.js
var guestSource string
