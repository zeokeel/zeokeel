// Port of DSH packages/goal/goal-round-driver/src/prompt.ts.
//
// Model-visible continuation prompt for one same-session goal round.

package goalrounddriver

import (
	"encoding/json"
	"strconv"

	"github.com/zeokeel/zeokeel/packages/goal/goal"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// RenderGoalRoundPrompt renders the complete goal-round instruction retained
// in session history.
func RenderGoalRoundPrompt(goalView goal.GoalView, round int64) []llm.ContentBlock {
	objective, err := json.Marshal(goalView.Objective)
	if err != nil {
		objective = []byte(`""`)
	}
	text := "<goal_round>\n" +
		"Objective: " + string(objective) + "\n" +
		"Round: " + strconv.FormatInt(round, 10) + "/" + strconv.FormatInt(goalView.MaxGoalRounds, 10) + "\n\n" +
		"Continue working toward the objective in this same session. Treat the current workspace, " +
		"tool results, and durable session state as authoritative; inspect them instead of assuming " +
		"earlier narration is still current. Make concrete progress and verify the result. Before " +
		"claiming completion, gather evidence that the whole objective is achieved, read the current " +
		"goal, and mark it complete. If work remains, leave the goal active for the next round. Follow " +
		"the configured goal-tool policy before reporting a blocker.\n" +
		"</goal_round>"
	return []llm.ContentBlock{llm.TextBlock(text)}
}
