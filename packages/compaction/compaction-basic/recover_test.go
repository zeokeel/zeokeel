package compactionbasic

import (
	"errors"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// compactionRecover dispatches the `compaction/summary-error` seam with no
// registered recovery listener.
func compactionRecover(ctx cordis.Context, s *session.Session) (bool, error) {
	return compaction.RecoverSummaryError(ctx, compaction.SummaryErrorPayload{
		Session: s, SourceEventSeqs: []session.SessionSeq{0}, Error: errors.New("summarizer failed"),
	})
}
