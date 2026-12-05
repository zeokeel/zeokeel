// Help texts for the launcher, byte for byte the ones commander renders from
// DSH apps/cli/src/args.ts (the root program's `usage`/`description`/
// `addHelpText('after', …)` and the `plugin` subcommand's own help). The
// golden in testdata/cli-args.json holds the same text, captured from the
// published commander package by tools/dshgolden/cli-args.mjs.

package cli

// rootHelpText is `zeokeel --help` (and `zeokeel -h`): the launcher's own
// flags. Each app prints its own help after the launcher flags.
const rootHelpText = `Usage: zeokeel [--profile] <name> [options] [app-args...]
       zeokeel plugin --profile <name> <plugin-args...>

zeokeel: boot a DeepSeek Harness profile — an ordered stack of plugin-bundle
patch layers under your own overrides.

Arguments:
  args                           arguments for the booted profile's app (see:
                                 zeokeel --profile <name> --help)

Options:
  -V, --version                  output the version number
  --profile <name>               the profile under $ZEOKEEL_HOME/profiles to
                                 boot
  --from-default-profile <name>  replace a custom profile with a fresh copy of a
                                 shipped profile template
  --patch <path>                 extra patch-list overlay applied after the
                                 profile layer (repeatable)
  --dump-config                  print the composed profile tree and exit
  --dump-config-schema           print JSON Schema for profile entries and
                                 patches without mounting
  --dump-default-config          print the profile tree without its user layer
                                 or --patch overlays and exit

Examples:
  zeokeel web                               boot the web profile (same as: zeokeel --profile web)
  zeokeel rescue --from-default-profile web
                                            recreate rescue from the shipped web template, then boot it
  zeokeel headless "run the tests"          answer one task, print the result, and exit
  zeokeel tui --patch ./extra.yml           boot a custom profile with one extra overlay
  zeokeel tui --resume <session>            arguments after the launcher flags reach the app
  zeokeel web --help                        the web app's own flags and help
  zeokeel plugin --profile web list         list, enable, disable, or configure a profile's rows

`

// pluginHelpText is `zeokeel plugin --help`: the plugin command's own help.
const pluginHelpText = `Usage: zeokeel plugin [options] [args...]

manage a profile's plugins: compiled-in rows can be listed, enabled, disabled,
and configured from the command line

Arguments:
  args              plugin command and its arguments (list, enable <entry-id>,
                    disable <entry-id>, config <entry-id> [json])

Options:
  --profile <name>  the profile whose plugins to manage (initialized on first
                    use)
  -h, --help        show this help
`
