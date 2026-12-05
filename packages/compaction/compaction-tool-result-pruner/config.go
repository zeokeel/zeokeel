// Port of DSH packages/compaction/compaction-tool-result-pruner/src/config.ts.
//
// Configuration resolution for deterministic tool-result pruning.

package compactiontoolresultpruner

import "fmt"

// PruneMarker is the fixed marker substituted for every removed middle span.
const PruneMarker = "\n\n[... tool result middle pruned ...]\n\n"

// Defaults are the low-friction defaults for coding-agent tool output.
var Defaults = ResolvedConfig{ThresholdChars: 8192, HeadChars: 4096, TailChars: 1024}

// ConfigKeys are the only accepted configuration keys, in DSH order.
var ConfigKeys = []string{"thresholdChars", "headChars", "tailChars"}

// CodePointLength counts Unicode code points without splitting surrogate
// pairs (DSH `Array.from(text).length`).
func CodePointLength(text string) int { return len([]rune(text)) }

// UnknownConfigKeyError is DSH's stale-key rejection.
type UnknownConfigKeyError struct{ Key string }

func (e *UnknownConfigKeyError) Error() string {
	return `ToolResultPruneConfig: unknown key "` + e.Key + `" (allowed: thresholdChars, headChars, tailChars)`
}

// ResolveConfig resolves and validates pruning budgets. config must already
// have had its key set validated (CheckConfigKeys); the typed struct cannot
// carry unknown keys.
func ResolveConfig(config ToolResultPruneConfig) (ResolvedConfig, error) {
	resolved := ResolvedConfig{
		ThresholdChars: Defaults.ThresholdChars,
		HeadChars:      Defaults.HeadChars,
		TailChars:      Defaults.TailChars,
	}
	if config.ThresholdChars != nil {
		resolved.ThresholdChars = *config.ThresholdChars
	}
	if config.HeadChars != nil {
		resolved.HeadChars = *config.HeadChars
	}
	if config.TailChars != nil {
		resolved.TailChars = *config.TailChars
	}
	if err := assertPositiveInteger("thresholdChars", resolved.ThresholdChars); err != nil {
		return ResolvedConfig{}, err
	}
	if err := assertNonNegativeInteger("headChars", resolved.HeadChars); err != nil {
		return ResolvedConfig{}, err
	}
	if err := assertNonNegativeInteger("tailChars", resolved.TailChars); err != nil {
		return ResolvedConfig{}, err
	}
	emitted := resolved.HeadChars + CodePointLength(PruneMarker) + resolved.TailChars
	if emitted > resolved.ThresholdChars {
		return ResolvedConfig{}, fmt.Errorf(
			"ToolResultPruneConfig: headChars + marker + tailChars (%d) must be at most thresholdChars (%d)",
			emitted, resolved.ThresholdChars,
		)
	}
	return resolved, nil
}

// CheckConfigKeys rejects keys the policy does not accept.
func CheckConfigKeys(keys []string) error {
	for _, key := range keys {
		if key != "thresholdChars" && key != "headChars" && key != "tailChars" {
			return &UnknownConfigKeyError{Key: key}
		}
	}
	return nil
}

func assertPositiveInteger(name string, value int) error {
	if value <= 0 {
		return fmt.Errorf("ToolResultPruneConfig: %s (%d) must be a positive integer", name, value)
	}
	return nil
}

func assertNonNegativeInteger(name string, value int) error {
	if value < 0 {
		return fmt.Errorf("ToolResultPruneConfig: %s (%d) must be a non-negative integer", name, value)
	}
	return nil
}
