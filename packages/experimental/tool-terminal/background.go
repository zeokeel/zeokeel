// Port of DSH packages/experimental/tool-terminal/src/background.ts.
//
// Generic-job adaptation for background terminal sends: the registry pull
// source over the backend's consuming send reader.

package toolterminal

import (
	"github.com/zeokeel/zeokeel/packages/jobs/jobs"
	"github.com/zeokeel/zeokeel/packages/terminal/terminal"
)

// SendSource adapts the backend's consuming send reader to a registry pull
// source. The reader has no offsets of its own — each call hands over what
// arrived since the previous one — so the source counts the bytes it
// delivered to keep the registry's cursor monotonic. It binds lazily because
// the send starts inside the job starter, after the registry admitted the
// job; a read before that point delivers nothing.
func SendSource(operation func() terminal.TerminalSendOperation) jobs.JobOutputSource {
	return jobs.JobOutputSource{
		Read: func(fromByte int64) jobs.JobSourceRead {
			live := operation()
			if live == nil {
				return jobs.JobSourceRead{Text: "", NextOffset: fromByte}
			}
			text := RenderSendRead(live.ReadOutput())
			return jobs.JobSourceRead{Text: text, NextOffset: fromByte + int64(len(text))}
		},
	}
}
