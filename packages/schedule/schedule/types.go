// Port of DSH packages/schedule/schedule/src/types.ts (and the
// browser-safe re-export of src/client.ts, whose only content is
// `export type * from './types.ts'`).
//
// Durable and model-facing Schedule value types. Field names, JSON tag
// spelling and marshalling order follow the DSH declarations, so the wire
// shape the generated typert client decodes is unchanged.

package schedule

import (
	"encoding/json"
)

// ScheduleID is a stable globally unique reminder identity (DSH
// `Branded<'ScheduleId'>`; Go has no branding, so it is a plain string with
// the same runtime value).
type ScheduleID = string

// ScheduleKind discriminators.
const (
	KindAfter  = "after"
	KindAt     = "at"
	KindEvery  = "every"
	KindDaily  = "daily"
	KindWeekly = "weekly"
	KindCron   = "cron"
	KindRRule  = "rrule"
)

// Task statuses (`active`, `paused`, `ended`). The stored-only `inactive`
// spelling of version-1 rows decodes to `ended`.
const (
	StatusActive   = "active"
	StatusPaused   = "paused"
	StatusEnded    = "ended"
	statusInactive = "inactive"
)

// ScheduleRecord is one authoritative timing record of any kind (DSH
// `ScheduleRecord`, a discriminated union). A record carries exactly the
// members its Kind declares; every other member is omitted.
//
// Marshalling order matches DSH's decoded record literals for every kind:
// after/at/every keep the one-shot member order, daily/weekly/cron/rrule the
// wall-clock one.
type ScheduleRecord struct {
	// ID is the globally unique task identity.
	ID string `json:"id"`
	// Kind discriminates the rule.
	Kind string `json:"kind"`
	// Title is the stored task name; already trimmed, non-empty, and at most
	// MAX_TITLE_LENGTH characters.
	Title string `json:"title"`
	// Prompt is the trimmed reminder content supplied at creation.
	Prompt string `json:"prompt"`
	// AfterSeconds is the positive safe-integer delay accepted at creation
	// (`after`).
	AfterSeconds *float64 `json:"afterSeconds,omitempty"`
	// EverySeconds is the fixed safe-integer interval, never below
	// MIN_EVERY_INTERVAL_SECONDS (`every`).
	EverySeconds *float64 `json:"everySeconds,omitempty"`
	// Time is the local time normalized to HH:mm:ss.SSS (`daily`, `weekly`).
	Time string `json:"time,omitempty"`
	// TimeZone is the explicit IANA zone (`daily`, `weekly`, `cron`).
	TimeZone string `json:"timeZone,omitempty"`
	// Weekdays are the unique ascending ISO weekdays, Monday 1 through Sunday
	// 7 (`weekly`).
	Weekdays []float64 `json:"weekdays,omitempty"`
	// Expression is the canonical five-field cron expression (`cron`).
	Expression string `json:"expression,omitempty"`
	// RRule is one normalized DTSTART line and one RRULE line (`rrule`).
	RRule string `json:"rrule,omitempty"`
	// ScheduledAt is the committed UTC instant: the next unaccepted
	// occurrence while active, or the final occurrence once ended.
	ScheduledAt string `json:"scheduledAt"`
}

// IsRecurring reports whether the record uses a recurring rule (DSH
// `isRecurringScheduleRecord`).
func (r ScheduleRecord) IsRecurring() bool {
	switch r.Kind {
	case KindEvery, KindDaily, KindWeekly, KindCron, KindRRule:
		return true
	}
	return false
}

// ScheduleSessionCreateSpec are the values used when a target creates a
// Session. Pointers distinguish an omitted member from an empty one, which the
// untrusted boundary refuses.
type ScheduleSessionCreateSpec struct {
	// Cwd is the project directory of the created Session, which joins the
	// Workspace registered there; nil omits it (the Host project directory).
	Cwd *string `json:"cwd,omitempty"`
	// AgentPreset is the agent preset of the created Session; nil omits it
	// (the default preset).
	AgentPreset *string `json:"agentPreset,omitempty"`
}

// CwdValue is the creation directory, or "" when omitted.
func (s ScheduleSessionCreateSpec) CwdValue() string {
	if s.Cwd == nil {
		return ""
	}
	return *s.Cwd
}

// AgentPresetValue is the creation preset, or "" when omitted.
func (s ScheduleSessionCreateSpec) AgentPresetValue() string {
	if s.AgentPreset == nil {
		return ""
	}
	return *s.AgentPreset
}

// ScheduleTarget is the stored delivery destination of a task; it is
// independent of the Session that manages the task.
type ScheduleTarget struct {
	// Kind is `session`, `new_once`, or `new`.
	Kind string `json:"kind"`
	// SessionID is the receiving Session (`session`) or the reserved Session
	// identity (`new_once`).
	SessionID string `json:"sessionId,omitempty"`
	// Create are the creation values of a Session-creating target; always
	// present (possibly empty) on a stored `new_once`/`new` destination.
	Create *ScheduleSessionCreateSpec `json:"create,omitempty"`
}

// Target kinds.
const (
	TargetSession = "session"
	TargetNewOnce = "new_once"
	TargetNew     = "new"
)

// ScheduleTargetRequest is a destination accepted by create and edit; the
// Host reserves the `new_once` Session id.
type ScheduleTargetRequest struct {
	// Kind is `session`, `new_once`, or `new`.
	Kind string `json:"kind"`
	// SessionID is the existing Session that receives each delivery
	// (`session`).
	SessionID string `json:"sessionId,omitempty"`
	// Create are the creation values, when the caller supplied them.
	Create *ScheduleSessionCreateSpec `json:"create,omitempty"`
}

// ScheduleDeliveryReceipt is a durable Session inbox delivery
// acknowledgment, not model execution completion.
type ScheduleDeliveryReceipt struct {
	// ScheduledAt is the canonical UTC occurrence target for timed delivery,
	// or the time sampled after target resolution and before enqueue for
	// manual and source delivery; those deliveries do not change the task's
	// scheduled occurrence.
	ScheduledAt string `json:"scheduledAt"`
	// DeliveredAt is the canonical UTC time sampled after Session persistence
	// acknowledged delivery.
	DeliveredAt string `json:"deliveredAt"`
	// MessageID is the identity of the delivered message, shared by tasks in
	// one recurring batch.
	MessageID string `json:"messageId"`
	// TargetSessionID is the Session that durably accepted the delivered
	// message, always on the wire: a version-1 receipt that stored none is
	// normalized from the task's target when it is read (DSH's
	// `deliveryReceiptSchema` transform does the same).
	TargetSessionID string `json:"targetSessionId"`
}

// ScheduleDeliveryRecord is a saved inbox delivery with the task's stored
// instruction snapshot, when recorded by this Host.
type ScheduleDeliveryRecord struct {
	ScheduleDeliveryReceipt
	// Prompt is the stored task instruction snapshot for this occurrence,
	// excluding delivery-added framing and source data; nil for legacy
	// receipts.
	Prompt *string `json:"prompt,omitempty"`
}

// ScheduleDeliveryHistory is the retained saved deliveries of one task.
type ScheduleDeliveryHistory struct {
	// Records are the retained deliveries in append order.
	Records []ScheduleDeliveryRecord `json:"records"`
	// EarlierRecordsUnavailable reports whether deliveries before the saved
	// records may exist; the Host never reconstructs them.
	EarlierRecordsUnavailable bool `json:"earlierRecordsUnavailable"`
	// EarlierRecordsPruned reports whether a retention limit removed saved
	// records.
	EarlierRecordsPruned bool `json:"earlierRecordsPruned"`
}

// SchedulePendingDelivery reserves the Session identity of one in-flight
// `new` delivery.
type SchedulePendingDelivery struct {
	// TargetSessionID is the reserved Session identity.
	TargetSessionID string `json:"targetSessionId"`
}

// DeliveryRetentionBounds are the configured limits applied when appending
// one task's delivery receipt.
type DeliveryRetentionBounds struct {
	// Days is the retained window, measured back from the acknowledgment
	// being appended.
	Days float64 `json:"days"`
	// Records is the maximum retained records per task; the newest survive.
	Records float64 `json:"records"`
}

// ScheduleCatalogEntry is browser-safe Host task state: the authoritative
// record plus delivery bookkeeping.
type ScheduleCatalogEntry struct {
	ScheduleRecord
	// Target is the destination of the next delivery.
	Target ScheduleTarget `json:"target"`
	// InvolvedSessionIDs are the Sessions told about later changes while
	// their Agent is live: the creating and editing Agent Sessions and each
	// existing or reserved target Session. Sessions created by a `new` target
	// are excluded.
	InvolvedSessionIDs []string `json:"involvedSessionIds"`
	// Status is `active`, `paused`, or `ended`; only `active` tasks have a
	// timer obligation.
	Status string `json:"status"`
	// CreatedAt is the canonical UTC creation time.
	CreatedAt string `json:"createdAt,omitempty"`
	// UpdatedAt is the canonical UTC time of the latest stored change.
	UpdatedAt string `json:"updatedAt,omitempty"`
	// ExecutionActive reports that the latest delivery is queued or running
	// in its reused target Session.
	ExecutionActive bool `json:"executionActive,omitempty"`
	// DeliveryFloorEndsAt ends the minimum delivery interval, present while
	// it remains in the future.
	DeliveryFloorEndsAt string `json:"deliveryFloorEndsAt,omitempty"`
	// LastDelivery is the most recent durably acknowledged inbox delivery,
	// when available.
	LastDelivery *ScheduleDeliveryReceipt `json:"lastDelivery,omitempty"`
}

// DailyInput is the daily local-time selector accepted by creation and
// timing edits.
type DailyInput struct {
	// Time is the local HH:mm:ss time with optional one-to-three fractional
	// digits.
	Time string `json:"time"`
	// TimeZone is an explicit UTC or IANA Area/Location zone.
	TimeZone string `json:"time_zone"`
}

// WeeklyInput is the weekly local-time and weekday selector accepted by
// creation and timing edits.
type WeeklyInput struct {
	// Time is the local HH:mm:ss time with optional one-to-three fractional
	// digits.
	Time string `json:"time"`
	// TimeZone is an explicit UTC or IANA Area/Location zone.
	TimeZone string `json:"time_zone"`
	// Weekdays are the non-empty ISO weekday set, Monday 1 through Sunday 7,
	// without repetitions.
	Weekdays []any `json:"weekdays"`
}

// CronInput is the five-field cron selector accepted by creation and timing
// edits.
type CronInput struct {
	// Expression is a five-field Vixie cron expression.
	Expression string `json:"expression"`
	// TimeZone is an explicit UTC or IANA Area/Location zone.
	TimeZone string `json:"time_zone"`
}

// LocalAtInput is the structured local-calendar selector accepted by
// creation and timing edits.
type LocalAtInput struct {
	// Date is a four-digit ISO calendar date.
	Date string `json:"date"`
	// Time is the local wall-clock time with optional one-to-three digit
	// milliseconds.
	Time string `json:"time"`
	// TimeZone is an explicit UTC or IANA Area/Location zone.
	TimeZone string `json:"time_zone"`
}

// ScheduleTiming is the timing accepted by the shared management API (DSH
// `ScheduleTiming`, a discriminated union). Exactly the member its Kind names
// is set; Raw keeps the received value for the exact-key check at the
// untrusted boundary.
type ScheduleTiming struct {
	// Raw is the received JSON value.
	Raw json.RawMessage `json:"-"`
	// Kind is `after`, `at`, `every`, `daily`, `weekly`, `cron`, or `rrule`.
	Kind string `json:"kind"`
	// AfterSeconds is the `after` selector.
	AfterSeconds *float64 `json:"after_seconds,omitempty"`
	// At is the `at` selector: an explicit-offset string or a local calendar
	// object.
	At json.RawMessage `json:"at,omitempty"`
	// EverySeconds is the `every` selector.
	EverySeconds *float64 `json:"every_seconds,omitempty"`
	// Daily is the `daily` selector.
	Daily *DailyInput `json:"daily,omitempty"`
	// Weekly is the `weekly` selector.
	Weekly *WeeklyInput `json:"weekly,omitempty"`
	// Cron is the `cron` selector.
	Cron *CronInput `json:"cron,omitempty"`
	// RRule is the `rrule` selector.
	RRule *string `json:"rrule,omitempty"`
}

// UnmarshalJSON keeps the received value and decodes the union members.
func (t *ScheduleTiming) UnmarshalJSON(data []byte) error {
	type shadow ScheduleTiming
	var decoded shadow
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*t = ScheduleTiming(decoded)
	t.Raw = append(json.RawMessage(nil), data...)
	return nil
}

// ScheduleCreateRequest is the Host task creation request.
type ScheduleCreateRequest struct {
	// Title is the task name of at most MAX_TITLE_LENGTH characters,
	// non-empty after trimming.
	Title string `json:"title"`
	// Prompt is the instruction sent at each occurrence; non-empty after
	// trimming.
	Prompt string `json:"prompt"`
	// Timing is the authoritative typed timing with at least one future
	// occurrence.
	Timing ScheduleTiming `json:"timing"`
	// Target is the delivery destination; nil creates one Session at first
	// delivery and reuses it.
	Target *ScheduleTargetRequest `json:"target,omitempty"`
}

// ScheduleListRequest is the Host-wide task list request.
type ScheduleListRequest struct {
	// Active true lists only active tasks; false lists only paused and ended
	// tasks; nil lists all tasks.
	Active *bool `json:"active,omitempty"`
	// Limit is the page size from 1 through MAX_LIST_LIMIT; nil is
	// DEFAULT_LIST_LIMIT.
	Limit *float64 `json:"limit,omitempty"`
	// Offset is the number of sorted tasks to skip; nil is 0.
	Offset *float64 `json:"offset,omitempty"`
}

// ScheduleListResult is one page of the Host-wide task list; active tasks
// come first, ordered by next occurrence.
type ScheduleListResult struct {
	// Items are the tasks in this page.
	Items []ScheduleCatalogEntry `json:"items"`
	// Shown is the number of tasks in this page.
	Shown int `json:"shown"`
	// Total is the number of tasks that match the filter.
	Total int `json:"total"`
	// Limit is the applied page size.
	Limit float64 `json:"limit"`
	// Offset is the applied offset.
	Offset float64 `json:"offset"`
}

// ScheduleViewRequest reads one task by canonical identity.
type ScheduleViewRequest struct {
	// ID is the task to read.
	ID string `json:"id"`
}

// ScheduleNotFoundResult is a non-mutating miss for an unknown task identity.
type ScheduleNotFoundResult struct {
	// ID is the requested task identity.
	ID string `json:"id"`
	// Code is `schedule_not_found`.
	Code string `json:"code"`
}

// SchedulePatch are the fields changed together by one atomic update; an
// omitted field keeps its stored value.
type SchedulePatch struct {
	// Title is the replacement task name.
	Title *string `json:"title,omitempty"`
	// Prompt is the replacement instruction.
	Prompt *string `json:"prompt,omitempty"`
	// Timing is the replacement timing; a changed rule recomputes the next
	// occurrence.
	Timing *ScheduleTiming `json:"timing,omitempty"`
	// Target is the replacement destination.
	Target *ScheduleTargetRequest `json:"target,omitempty"`
	// Active false pauses the task; true resumes a recurrence from its first
	// future occurrence.
	Active *bool `json:"active,omitempty"`
}

// IsEmpty reports whether the patch names no field.
func (p SchedulePatch) IsEmpty() bool {
	return p.Title == nil && p.Prompt == nil && p.Timing == nil && p.Target == nil && p.Active == nil
}

// OptionalString distinguishes an absent JSON member from an explicit null
// (DSH `string | null` optional members compared with `!== undefined`).
type OptionalString struct {
	// Present reports whether the member appeared.
	Present bool
	// Value is the decoded value; nil for JSON null.
	Value *string
}

// UnmarshalJSON records presence and decodes null as a nil Value.
func (o *OptionalString) UnmarshalJSON(data []byte) error {
	o.Present = true
	if string(data) == "null" {
		o.Value = nil
		return nil
	}
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	o.Value = &value
	return nil
}

// MarshalJSON writes the member back.
func (o OptionalString) MarshalJSON() ([]byte, error) {
	if o.Value == nil {
		return []byte("null"), nil
	}
	return json.Marshal(*o.Value)
}

// ScheduleEditRequest is one closed edit operation.
type ScheduleEditRequest struct {
	// ID is the task to change or remove.
	ID string `json:"id"`
	// Action is `update` or `delete`.
	Action string `json:"action"`
	// Patch are the fields to change; required for `update`.
	Patch *SchedulePatch `json:"patch,omitempty"`
	// ExpectedUpdatedAt is the `updatedAt` value the editor read; a different
	// stored value returns `schedule_conflict`.
	ExpectedUpdatedAt OptionalString `json:"expectedUpdatedAt,omitempty"`
}

// UnmarshalJSON distinguishes an absent `expectedUpdatedAt` from null.
func (r *ScheduleEditRequest) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	type shadow struct {
		ID      string          `json:"id"`
		Action  string          `json:"action"`
		Patch   *SchedulePatch  `json:"patch,omitempty"`
		Ignored json.RawMessage `json:"expectedUpdatedAt,omitempty"`
	}
	var decoded shadow
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	r.ID, r.Action, r.Patch = decoded.ID, decoded.Action, decoded.Patch
	r.ExpectedUpdatedAt = OptionalString{}
	if raw, ok := fields["expectedUpdatedAt"]; ok {
		var expected OptionalString
		if err := expected.UnmarshalJSON(raw); err != nil {
			return err
		}
		r.ExpectedUpdatedAt = expected
	}
	return nil
}

// Edit actions.
const (
	EditUpdate = "update"
	EditDelete = "delete"
)

// ScheduleConflictResult is a non-mutating refusal: the stored task changed
// after the editor read it.
type ScheduleConflictResult struct {
	// ID is the requested task identity.
	ID string `json:"id"`
	// Code is `schedule_conflict`.
	Code string `json:"code"`
}

// ScheduleDeleteResult is a deletion outcome, including the non-mutating
// not-found result.
type ScheduleDeleteResult struct {
	// ID is the requested task identity.
	ID string `json:"id"`
	// Deleted reports whether the task was removed.
	Deleted bool `json:"deleted"`
	// Code is `schedule_not_found` when Deleted is false.
	Code string `json:"code,omitempty"`
}

// ScheduleRunRequest is a manual execution request from the human task
// manager.
type ScheduleRunRequest struct {
	// ID is the task to run now.
	ID string `json:"id"`
}

// ScheduleExecutionPendingResult is a non-mutating refusal: one execution of
// this task already owns its admission slot.
type ScheduleExecutionPendingResult struct {
	// ID is the requested task identity.
	ID string `json:"id"`
	// Code is `schedule_execution_pending`.
	Code string `json:"code"`
}

// ScheduleDeleteInactiveResult is the successful Host-wide removal of every
// ended task, whether or not any remained.
type ScheduleDeleteInactiveResult struct {
	// Deleted are the ended task rows this call removed; zero when the Host
	// held none.
	Deleted int `json:"deleted"`
}

// DeliveryLimits is the effective delivery configuration read without
// loading or activating a task.
type DeliveryLimits struct {
	// NewSessionIntervalSeconds is the minimum spacing between deliveries
	// that each create a Session, in seconds.
	NewSessionIntervalSeconds float64 `json:"newSessionIntervalSeconds"`
}

// ScheduleDeliveryHistoryRequest is a bounded newest-first query over the
// saved deliveries of one task.
type ScheduleDeliveryHistoryRequest struct {
	// ID is the task whose saved deliveries are read.
	ID string `json:"id"`
	// Limit is the required safe-integer page size from 1 through 100.
	Limit float64 `json:"limit"`
	// Before is the message identity of the oldest entry in the previous
	// page; excluded from this page.
	Before OptionalString `json:"before,omitempty"`
}

// UnmarshalJSON distinguishes an absent `before` from null.
func (r *ScheduleDeliveryHistoryRequest) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if err := json.Unmarshal(fields["id"], &r.ID); err != nil {
		return err
	}
	if raw, ok := fields["limit"]; ok {
		if err := json.Unmarshal(raw, &r.Limit); err != nil {
			return err
		}
	}
	r.Before = OptionalString{}
	if raw, ok := fields["before"]; ok {
		var before OptionalString
		if err := before.UnmarshalJSON(raw); err != nil {
			return err
		}
		r.Before = before
	}
	return nil
}

// ScheduleDeliveryHistoryPage is one newest-first page of saved deliveries.
type ScheduleDeliveryHistoryPage struct {
	// ID is the task whose saved deliveries this page lists.
	ID string `json:"id"`
	// Records are the saved deliveries, newest first.
	Records []ScheduleDeliveryRecord `json:"records"`
	// EarlierRecordsUnavailable reports whether earlier deliveries may exist.
	EarlierRecordsUnavailable bool `json:"earlierRecordsUnavailable"`
	// EarlierRecordsPruned reports whether a retention limit removed records.
	EarlierRecordsPruned bool `json:"earlierRecordsPruned"`
	// Retention are the current Host retention limits.
	Retention DeliveryRetentionBounds `json:"retention"`
	// NextBefore is the cursor for the next page; present only when older
	// saved records remain.
	NextBefore string `json:"nextBefore,omitempty"`
}

// ScheduleDeliveryHistoryMiss is a non-mutating miss: the task or the page
// cursor does not exist.
type ScheduleDeliveryHistoryMiss struct {
	// ID is the requested task identity.
	ID string `json:"id"`
	// Code is `schedule_not_found` or `delivery_cursor_not_found`.
	Code string `json:"code"`
}

// History miss codes.
const (
	CodeScheduleNotFound       = "schedule_not_found"
	CodeDeliveryCursorNotFound = "delivery_cursor_not_found"
	CodeScheduleConflict       = "schedule_conflict"
	CodeExecutionPending       = "schedule_execution_pending"
)

// Remote failure codes of this package (DSH RemoteErrorDetailsMap merges).
const (
	// RemoteErrorInputInvalid reports a request that failed validation
	// before it was stored; its details carry `inputCode`.
	RemoteErrorInputInvalid = "schedule/input-invalid"
	// RemoteErrorTargetArchived reports a delivery or run that reached a
	// `session` target the Workspace registry lists as archived.
	RemoteErrorTargetArchived = "schedule/target-archived"
)

// EvChanged is the `schedule/changed` event name (DSH `@mode emit`).
const EvChanged = "schedule/changed"

// EvResolveAgent is the `schedule/resolve-agent` waterfall event name.
const EvResolveAgent = "schedule/resolve-agent"

// ErrorView is the stable two-field failure shape the model-facing tools
// return (DSH `DeclaredError` plus the internal fallback).
type ErrorView struct {
	// Code is the stable Schedule input code, `subagent_session`, or
	// `internal_error`.
	Code string `json:"code"`
	// Message is the stable diagnostic.
	Message string `json:"message"`
}

// ListPageView is the reported page of the model-facing list tool.
type ListPageView struct {
	// Items are the reported tasks in this page.
	Items any `json:"items"`
	// Shown is the number of tasks in this page.
	Shown int `json:"shown"`
	// Total is the number of tasks that match the filter.
	Total int `json:"total"`
	// Limit is the applied page size.
	Limit float64 `json:"limit"`
	// Offset is the applied offset.
	Offset float64 `json:"offset"`
}

// FormatCount renders a number the way JavaScript's String(value) does.
func FormatCount(value float64) string { return jsNumber(value) }
