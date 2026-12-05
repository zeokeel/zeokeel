// Port of DSH packages/compaction/compaction-tool-result-pruner/src/index.ts.
//
// Replay-safe, model-free tool-result pruning service.

package compactiontoolresultpruner

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/compaction/compaction"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	tokenmeter "github.com/zeokeel/zeokeel/packages/llm/token-meter"
	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name (DSH exports no `name`; the Loader row is the
// package name).
const Name = "compaction-tool-result-pruner"

// ServiceName is the Cordis service name (`ctx.toolResultPruner`).
const ServiceName = "toolResultPruner"

// Key is the `toolResultPruner` service.
var Key = cordis.NewServiceKey[*ToolResultPruner](ServiceName)

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("thresholdChars", schemastery.Natural().Min(1).Default(Defaults.ThresholdChars)),
	schemastery.Field("headChars", schemastery.Natural().Default(Defaults.HeadChars)),
	schemastery.Field("tailChars", schemastery.Natural().Default(Defaults.TailChars)),
)

// ToolResultPruner is the deterministic head/middle/tail pruning service for
// current tool-result surface nodes.
type ToolResultPruner struct {
	ctx cordis.Context
	// Config is the resolved and immutable character budgets.
	Config ResolvedConfig
}

// NewToolResultPruner creates the service value.
func NewToolResultPruner(ctx cordis.Context, config ResolvedConfig) *ToolResultPruner {
	return &ToolResultPruner{ctx: ctx, Config: config}
}

// MeasureContent measures text content in Unicode code points; non-text
// blocks cost zero.
func (p *ToolResultPruner) MeasureContent(blocks []llm.ContentBlock) int {
	chars := 0
	for _, block := range blocks {
		if block.Type == llm.BlockText {
			chars += CodePointLength(block.Text)
		}
	}
	return chars
}

// PruneContent replaces an over-budget text middle while retaining rich-block
// order. Text slicing is by Unicode code point, so a retained boundary cannot
// split a surrogate pair. nil reports content within budget.
func (p *ToolResultPruner) PruneContent(blocks []llm.ContentBlock) ([]llm.ContentBlock, error) {
	totalChars := p.MeasureContent(blocks)
	if totalChars <= p.Config.ThresholdChars {
		return nil, nil
	}
	removedStart := p.Config.HeadChars
	removedEnd := totalChars - p.Config.TailChars
	pruned := make([]llm.ContentBlock, 0, len(blocks))
	consumed, markerInserted := 0, false
	for _, block := range blocks {
		if block.Type != llm.BlockText {
			pruned = append(pruned, block)
			continue
		}
		points := []rune(block.Text)
		blockStart := consumed
		blockEnd := blockStart + len(points)
		headEnd := min(len(points), max(0, removedStart-blockStart))
		tailStart := min(len(points), max(0, removedEnd-blockStart))
		intersects := blockStart < removedEnd && blockEnd > removedStart
		marker := ""
		if intersects && !markerInserted {
			marker = PruneMarker
		}
		if marker != "" {
			markerInserted = true
		}
		text := string(points[:headEnd]) + marker + string(points[tailStart:])
		if len(text) > 0 {
			block.Text = text
			pruned = append(pruned, block)
		}
		consumed = blockEnd
	}
	if !markerInserted {
		return nil, errors.New("tool-result prune: failed to locate the removed text span")
	}
	charsAfter := p.MeasureContent(pruned)
	if charsAfter > p.Config.ThresholdChars || charsAfter >= totalChars {
		return nil, errors.New("tool-result prune: replacement must be smaller and within threshold")
	}
	return pruned, nil
}

// PruneSession prunes every over-budget tool result from one stable
// current-surface snapshot. Each replacement preserves the complete event data
// except for `content`, cites the shadowed node, and is immediately preceded
// by a `compaction/prune` shadow-price event.
func (p *ToolResultPruner) PruneSession(s *session.Session) (PruneResult, error) {
	type candidate struct {
		seq   session.SessionSeq
		event session.SessionEvent
	}
	var candidates []candidate
	for _, seq := range s.Surface().Nodes() {
		//nolint:staticcheck // DSH: existing Session history read; migration deferred.
		event, ok := s.EventAt(seq)
		if ok && event.Type == session.EventToolResult {
			candidates = append(candidates, candidate{seq: seq, event: event})
		}
	}
	meter, ok := p.ctx.Get(tokenmeter.Key)
	if !ok || meter == nil {
		return PruneResult{}, errors.New("tool-result prune: the tokenMeter service is not available")
	}

	result := PruneResult{Pruned: []PrunedEntry{}}
	for _, entry := range candidates {
		original, err := s.DeriveEventMessage(entry.event)
		if err != nil {
			return result, err
		}
		if original == nil {
			continue
		}
		content, err := p.PruneContent(original.Content)
		if err != nil {
			return result, err
		}
		if content == nil {
			continue
		}
		charsBefore := p.MeasureContent(original.Content)
		charsAfter := p.MeasureContent(content)
		message := llm.FreezeMessage(*original)
		message.Content = content
		// Shadow-price protocol: the metering event and its replacement are
		// appended synchronously adjacent.
		if _, err := s.Append(compaction.EventPrune, compaction.PruneData{
			ShadowedRange:      compaction.ShadowedRange{Start: entry.seq, End: entry.seq},
			ShadowedSeqs:       []session.SessionSeq{entry.seq},
			ShadowedTokenCount: float64(tokenmeter.EstimateMessage(*original)),
		}, nil); err != nil {
			return result, err
		}
		data, err := prunerReplacementData(entry.event, message)
		if err != nil {
			return result, err
		}
		replacement, err := s.Append(session.EventToolResult, data, &session.SurfaceIntent{
			SurfaceOp:       session.ReplaceOp(entry.seq, entry.seq),
			SourceEventSeqs: []session.SessionSeq{entry.seq},
		})
		if err != nil {
			return result, err
		}
		result.Pruned = append(result.Pruned, PrunedEntry{
			OriginalSeq:    entry.seq,
			ReplacementSeq: replacement.Seq,
			CallID:         original.ToolCallID,
			CharsBefore:    charsBefore,
			CharsAfter:     charsAfter,
		})
		result.CharsRemoved += charsBefore - charsAfter
	}
	return result, nil
}

// prunerReplacementData clones the original payload with only its message
// replaced, preserving every other member (isError, error, meta, unknown
// fields) and its position.
func prunerReplacementData(event session.SessionEvent, message llm.Message) (sf.Value, error) {
	object, ok := sf.AsObject(event.Data)
	if !ok {
		return nil, fmt.Errorf("tool-result prune at seq %d: payload is not an object", event.Seq)
	}
	cloned := object.Clone()
	raw, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	value, err := sf.ParseJSON(raw)
	if err != nil {
		return nil, err
	}
	cloned.Set("message", value)
	return cloned, nil
}

// Plugin is the `compaction-tool-result-pruner` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements the DSH `inject`.
func (*Plugin) Inject() []string { return []string{tokenmeter.ServiceName} }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config ToolResultPruneConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	if raw, ok := value.(map[string]any); ok {
		keys := make([]string, 0, len(raw))
		for key := range raw {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		if err := CheckConfigKeys(keys); err != nil {
			return err
		}
	}
	resolved, err := ResolveConfig(config)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(Key, NewToolResultPruner(ctx, resolved))
	return err
}
