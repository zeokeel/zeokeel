// Port of DSH packages/core/session/src/fork.ts.
//
// Fork seed construction over an exact source-event prefix.

package session

import sf "github.com/zeokeel/zeokeel/packages/session/session-format"

// BuildForkSeed copies an inclusive event prefix, marks its inherited cut, and
// closes its open tail with forked results and step/turn endings. The caller
// validates that boundary is an existing contiguous event seq. The result
// retains the source event values, followed by synthetic closers outside the
// inherited prefix.
func BuildForkSeed(events []SessionEvent, boundary SessionSeq) []SessionEvent {
	prefix := append([]SessionEvent{}, events[:boundary+1]...)
	prefix = append(prefix, SessionEvent{
		Type: EventEndSeed, Seq: boundary + 1, Time: events[boundary].Time,
		Data: sf.NewObject("inherited", true),
	})
	return append(prefix, OpenTurnClosers(prefix, CloseForked)...)
}
