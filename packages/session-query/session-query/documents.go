// Port of DSH packages/session-query/session-query/src/documents.ts: shared
// event metadata and semantic-document projection.

package sessionquery

import (
	"github.com/zeokeel/zeokeel/packages/core/session"
	catalog "github.com/zeokeel/zeokeel/packages/session/session-format-catalog"
)

// BuildSessionEventRecords projects a raw log into lightweight surface-aware
// event records, one per event in ascending seq order.
func BuildSessionEventRecords(sessionID session.SessionID, events []session.SessionEvent) ([]SessionEventRecord, error) {
	surfaceBySeq, err := classifySurface(events)
	if err != nil {
		return nil, err
	}
	records := make([]SessionEventRecord, len(events))
	for i, event := range events {
		records[i] = SessionEventRecord{SessionID: sessionID, Seq: event.Seq, Type: event.Type, Time: event.Time, Surface: surfaceOf(surfaceBySeq, event.Seq)}
	}
	return records, nil
}

// BuildSessionEventSearchDocuments builds first-party semantic documents for
// one complete raw event log, in ascending seq order; structural events are
// omitted.
func BuildSessionEventSearchDocuments(sessionID session.SessionID, events []session.SessionEvent) ([]SessionEventSearchDocument, error) {
	surfaceBySeq, err := classifySurface(events)
	if err != nil {
		return nil, err
	}
	documents := []SessionEventSearchDocument{}
	for _, event := range events {
		text := ExtractSessionEventText(event)
		if text == "" {
			continue
		}
		documents = append(documents, SessionEventSearchDocument{
			SessionEventRecord: SessionEventRecord{SessionID: sessionID, Seq: event.Seq, Type: event.Type, Time: event.Time, Surface: surfaceOf(surfaceBySeq, event.Seq)},
			Text:               text,
		})
	}
	return documents, nil
}

func surfaceOf(surfaceBySeq map[session.SessionSeq]SessionEventSurface, seq session.SessionSeq) SessionEventSurface {
	if surface, ok := surfaceBySeq[seq]; ok {
		return surface
	}
	return SurfaceLogOnly
}

func foldSurface(events []session.SessionEvent) (session.SurfaceFoldResult, error) {
	folded, err := session.FoldSurface(events, catalog.CurrentSessionMessageProjections)
	if err != nil {
		return session.SurfaceFoldResult{}, NewSessionQueryError("invalid session surface: "+err.Error(), CodeInvalidSurface, err)
	}
	return folded, nil
}

func classifySurface(events []session.SessionEvent) (map[session.SessionSeq]SessionEventSurface, error) {
	folded, err := foldSurface(events)
	if err != nil {
		return nil, err
	}
	result := map[session.SessionSeq]SessionEventSurface{}
	for _, seq := range folded.Nodes {
		result[seq] = SurfaceCurrent
	}
	for _, replacement := range folded.Replacements {
		for _, seq := range replacement.ShadowedSeqs {
			result[seq] = SurfaceShadowed
		}
	}
	return result, nil
}
