// Port of DSH packages/experimental/timeline/src/protocol.ts.

package timeline

// TimelineChannel is the authenticated RPC channel for Timeline edits.
const TimelineChannel = "/timeline"

// TimelineEdit is the method for applying a user edit.
const TimelineEdit = "edit"

// TimelineLocale is the method for reporting the owner browser's resolved UI language.
const TimelineLocale = "locale"

var (
	// browserLanguageSchema accepts only language identifiers supported for Timeline output.
	browserLanguageSchema = zEnum(OutputLanguages...)
	editSessionIDSchema   = zStr().Min(1).Max(256)
	// editRequestSchema validates user actions before they reach session state.
	editRequestSchema = zDiscriminated("action",
		zObject(
			zF("action", zLiteral("import")),
			zF("sessionId", editSessionIDSchema),
			zF("id", zStr().Min(1).Max(128)),
			zF("content", zStr().Max(CheckpointBytes)),
			zF("copy", zDefault(zBool(), func() any { return false })),
			zF("continue", zDefault(zBool(), func() any { return false })),
		).Strict(),
		zObject(
			zF("action", zLiteral("remove")), zF("sessionId", editSessionIDSchema), zF("tree", treeIDSchema),
			zF("draft", zOptional(zBool())),
		).Strict(),
		zObject(
			zF("action", zLiteral("control")), zF("sessionId", editSessionIDSchema), zF("target", controlTargetSchema),
			zF("id", annotationIDSchema), zF("intent", controlActionSchema), zF("text", annotationTextSchema),
		).Strict(),
		zObject(
			zF("action", zLiteral("delivery")), zF("sessionId", editSessionIDSchema), zF("id", annotationIDSchema),
			zF("delivery", controlDeliverySchema.Exclude("sending")),
		).Strict(),
		zObject(
			zF("action", zLiteral("annotate")), zF("sessionId", editSessionIDSchema), zF("target", annotationTargetSchema),
			zF("id", annotationIDSchema), zF("text", annotationTextSchema),
		).Strict(),
		zObject(
			zF("action", zLiteral("priority")), zF("sessionId", editSessionIDSchema), zF("tree", treeIDSchema),
			zF("task", taskIDSchema), zF("priority", prioritySchema),
		).Strict(),
	)
)

// UserEdit is a validated user action sent to the host (every action's
// members in one struct; Action selects which apply).
type UserEdit struct {
	Action    string            `json:"action"`
	SessionID string            `json:"sessionId"`
	ID        string            `json:"id,omitempty"`
	Content   string            `json:"content,omitempty"`
	Copy      bool              `json:"copy,omitempty"`
	Continue  bool              `json:"continue,omitempty"`
	Tree      string            `json:"tree,omitempty"`
	Draft     *bool             `json:"draft,omitempty"`
	Target    *AnnotationTarget `json:"target,omitempty"`
	Intent    string            `json:"intent,omitempty"`
	Text      string            `json:"text,omitempty"`
	Delivery  string            `json:"delivery,omitempty"`
	Task      string            `json:"task,omitempty"`
	Priority  Maybe[Ref]        `json:"priority,omitzero"`
}

// ImportResult is the `import` edit result.
type ImportResult struct {
	Action   string `json:"action"`
	Tree     string `json:"tree"`
	Reused   bool   `json:"reused"`
	Notified bool   `json:"notified"`
}

// RemoveResult is the `remove` edit result.
type RemoveResult struct {
	Action   string `json:"action"`
	Removed  bool   `json:"removed"`
	Notified bool   `json:"notified"`
	Draft    bool   `json:"draft"`
}

// ControlResult is the `control` edit result.
type ControlResult struct {
	Action     string     `json:"action"`
	Annotation Annotation `json:"annotation"`
	Dispatch   bool       `json:"dispatch"`
	Context    any        `json:"context"`
}

// AnnotateResult is the `annotate` edit result.
type AnnotateResult struct {
	Action     string     `json:"action"`
	Annotation Annotation `json:"annotation"`
	Context    any        `json:"context"`
}

// ActionResult is the `delivery` and `priority` edit result.
type ActionResult struct {
	Action string `json:"action"`
}

// ReportContext is the annotate context of a report discussion.
type ReportContext struct {
	Kind    string  `json:"kind"`
	Report  string  `json:"report"`
	Start   string  `json:"start"`
	End     string  `json:"end"`
	Level   int     `json:"level"`
	Summary Summary `json:"summary"`
}

// ProgressValue is a measured progress and status.
type ProgressValue struct {
	Progress float64 `json:"progress"`
	Status   string  `json:"status"`
}

// TaskContext is the annotate context of a tree or task discussion.
type TaskContext struct {
	Kind        string         `json:"kind"`
	Tree        string         `json:"tree"`
	TreeTitle   string         `json:"treeTitle"`
	Task        Ref            `json:"task"`
	TaskTitle   *string        `json:"taskTitle"`
	Status      Ref            `json:"status"`
	Progress    *ProgressValue `json:"progress"`
	Description string         `json:"description"`
	Note        string         `json:"note"`
	Priority    Ref            `json:"priority"`
	Details     string         `json:"details"`
}

// ControlContext is the control context of a new work request.
type ControlContext struct {
	Target    AnnotationTarget `json:"target"`
	TreeTitle *string          `json:"treeTitle,omitempty"`
	TaskTitle *string          `json:"taskTitle,omitempty"`
	full      bool
}

// MarshalJSON writes `{target}` or `{target, treeTitle, taskTitle}`.
func (c ControlContext) MarshalJSON() ([]byte, error) {
	if !c.full {
		return []byte(stringify(struct {
			Target AnnotationTarget `json:"target"`
		}{c.Target})), nil
	}
	return []byte(stringify(struct {
		Target    AnnotationTarget `json:"target"`
		TreeTitle *string          `json:"treeTitle"`
		TaskTitle *string          `json:"taskTitle"`
	}{c.Target, c.TreeTitle, c.TaskTitle})), nil
}

// parseUserEdit validates a raw edit (DSH `editRequestSchema.parse`).
func parseUserEdit(value any) (UserEdit, error) {
	return zDecode[UserEdit](editRequestSchema, value)
}
