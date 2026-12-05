// Port of DSH packages/goal/tool-goal/src/wrapup.ts.
//
// Model-visible wrap-up instruction for a terminal autonomous goal update.

package toolgoal

import "github.com/zeokeel/zeokeel/packages/llm/llm"

const grounding = "Report only what earlier rounds and tool results in this session actually establish; " +
	"when a detail is not in the session, say so instead of inventing it. "

// RenderWrapupContext renders the closing-message instruction injected after
// an autonomous goal round reports `complete` or `blocked` (blockedReason nil
// for `complete`), so the model still addresses the user once before the
// turn ends.
func RenderWrapupContext(objective string, blockedReason *string) []llm.ContentBlock {
	heading := "Objective: " + stringify(objective) + "\n"
	var text string
	if blockedReason == nil {
		text = "<goal_complete>\n" +
			heading +
			"The goal is marked complete and this autonomous run is ending. Write the closing " +
			"message to the user now: state the outcome, summarize what was done and how it was " +
			"verified, and point to the concrete results (files, commits, or other artifacts). " +
			grounding +
			"Note anything the user should review or do next. Address the user directly. Do not " +
			"call any more tools in this run; further work waits for the user's next instruction.\n" +
			"</goal_complete>"
	} else {
		text = "<goal_blocked>\n" +
			heading +
			"Blocked: " + stringify(*blockedReason) + "\n" +
			"The goal is marked blocked and this autonomous run is ending. Write the closing " +
			"message to the user now: state what has been completed so far, describe the concrete " +
			"blocking condition and what you tried, and say exactly what you need from the user to " +
			"continue. " +
			grounding +
			"Address the user directly. Do not call any more tools in this run; further work " +
			"waits for the user's next instruction.\n" +
			"</goal_blocked>"
	}
	return []llm.ContentBlock{llm.TextBlock(text)}
}
