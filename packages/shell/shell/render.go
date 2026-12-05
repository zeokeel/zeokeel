// Port of DSH packages/shell/shell/src/render.ts.
//
// Shared rendering helpers for the shell tools: the exit-status marker
// contract the tools' renderers emit.

package shell

import (
	"regexp"
	"strconv"
)

// ParsedExitStatus is the exit status recovered from a rendered result, with
// the output body it was split off from. Exactly one of ExitCode / Signal is
// meaningful: Signal != "" marks a signal kill.
type ParsedExitStatus struct {
	Body     string `json:"body"`
	ExitCode *int   `json:"exitCode,omitempty"`
	Signal   string `json:"signal,omitempty"`
}

var (
	signalMarker = regexp.MustCompile(`\n\[killed by signal: ([^\]\n]+)\]$`)
	exitMarker   = regexp.MustCompile(`\n\[exit code: (\d+)\]$`)
)

// ParseExitStatus splits a rendered shell-tool result into its output body
// and the structured exit status — the inverse of the `[exit code: N]` /
// `[killed by signal: X]` markers.
func ParseExitStatus(text string) ParsedExitStatus {
	if m := signalMarker.FindStringSubmatchIndex(text); m != nil {
		return ParsedExitStatus{Body: text[:m[0]], Signal: text[m[2]:m[3]]}
	}
	if m := exitMarker.FindStringSubmatchIndex(text); m != nil {
		code, _ := strconv.Atoi(text[m[2]:m[3]])
		return ParsedExitStatus{Body: text[:m[0]], ExitCode: &code}
	}
	zero := 0
	return ParsedExitStatus{Body: text, ExitCode: &zero}
}
