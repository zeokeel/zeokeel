# DSH CLI help captures

Byte-for-byte stdout of the published DeepSeek Harness CLI for the three command
surfaces `zeokeel` answers on, recorded 2026-12-04 from `dsh 0.2.2-rc.5`
(`@deepseek-ai/dsh` and `@deepseek-ai/dsh-web-app` 0.2.2-rc.5, the copy installed
under `$NVM_DIR`; `dsh -V` prints that version).

| file | command | bytes |
| --- | --- | --- |
| `root-help.txt` | `dsh --help` | 1820 |
| `plugin-help.txt` | `dsh plugin --help` | 414 |
| `web-help.txt` | `dsh web --help` | 1803 |

Each file is stdout only (stderr was redirected away), captured with stdout on a
pipe, i.e. at commander's default help width of 80 columns. They are compared
byte for byte by `apps/cli/help_golden_test.go` (root, plugin) and
`packages/bundle/web-app/help_golden_test.go` (web); each test renders the DSH
text for this product and lists the recorded deviations it applies.

DSH re-wraps the option help to `process.stdout.columns` when stdout is a TTY
(and skips wrapping below its 40-column minimum), while this build writes fixed
80-column text — the one layout difference left, recorded as deviation 13 in
`apps/cli/PARITY.md`. The captures therefore describe piped (or 80-column)
stdout; the literal `Examples:` block is the same at every width.

`web-help.txt` is the help portion of the capture. This machine's profile loads
two console plugins that print a banner to stdout after the help
(`[my-plugins/dsh-watcher] loaded`, `[normify] dsh-normify 0.5.4 …`); those lines
are local to the recording machine, not part of the command's help, so they were
dropped. Everything else is verbatim, including the trailing blank line commander
emits for the `addHelpText('after', …)` block.

Re-record with:

    dsh --help > testdata/dsh/root-help.txt
    dsh plugin --help > testdata/dsh/plugin-help.txt
    dsh web --help | sed '/^\[/,$d' > testdata/dsh/web-help.txt   # drop plugin banners

then run the two golden tests: a failure prints the first line that moved and its
neighbourhood.

Version note: the repository's PARITY pages track the DSH v0.2.3-alpha.3 source,
while the only published CLI on this machine is 0.2.2-rc.5. The `web` command's
flag table is identical in both — the option names, order, and descriptions
transcribed from the alpha.3 source reproduce this rc.5 rendering exactly, and
the only help differences are the ones the tests list.