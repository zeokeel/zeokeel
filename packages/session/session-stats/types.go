// Port of DSH packages/session/session-stats/src/types.ts (and the
// client.ts re-export, which has no host content).

package sessionstats

// SessionStatsProjection is the whole-log conversation figures (the
// `sessionStats` projection map entry, excluded from Session summaries).
// JSON member order matches DSH.
type SessionStatsProjection struct {
	// Turns is distinct turns carrying at least one closed step.
	Turns int `json:"turns"`
	// Steps is closed steps (`step/end` events).
	Steps int `json:"steps"`
	// LlmMs is summed model wall time over steps that assembled a message.
	LlmMs float64 `json:"llmMs"`
	// ToolMs is summed tool wall time over matched call/result pairs.
	ToolMs float64 `json:"toolMs"`
	// TtftMs is summed first-token latency over TtftSteps.
	TtftMs float64 `json:"ttftMs"`
	// TtftSteps is steps carrying a recorded first token.
	TtftSteps int `json:"ttftSteps"`
	// DecodeMs is summed decode wall time over usage-reporting steps.
	DecodeMs float64 `json:"decodeMs"`
	// DecodeTokens is summed provider output tokens over the same steps.
	DecodeTokens float64 `json:"decodeTokens"`
}
