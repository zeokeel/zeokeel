// Port of DSH packages/interaction/commands/src/brand.ts.
//
// Standalone command identities, without Cordis registration effects.

package commands

// CommandDefinitionId is the stable, plugin-owned identity of a command
// definition, independent of its name and copy.
type CommandDefinitionId string

// CommandId pairs one command execution's `command/run`/`command/done`
// lifecycle records with each other and with the `commands/execute`
// admission response. Minted by the executor, monotonic per service instance.
type CommandId string
