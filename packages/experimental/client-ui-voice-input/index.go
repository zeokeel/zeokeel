// Port of DSH packages/experimental/client-ui-voice-input/src/index.ts.
//
// Host marker for the optional browser voice input contribution. Browser
// behavior is provided by the client export.

package clientuivoiceinput

import cordis "github.com/zeokeel/zeokeel-kernel"

// Plugin is the Host entry: DSH's `export function apply(): void {}` has no
// Config, no `inject` and no service, so the row starts a fiber that does
// nothing. Everything the feature does lives in the package's `./client`
// export (composer microphone control, setup card, waveform), composed from
// the embedded DSH frontend by client/modules, and in the `speech` Remote
// namespace served by `packages/experimental/api-speech-to-text`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Activate implements cordis.Plugin (DSH's empty `apply`).
func (Plugin) Activate(cordis.Context, cordis.Value) error { return nil }
