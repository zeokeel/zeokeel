// Port of DSH packages/schedule/schedule/src/storage.ts.
//
// Durable Host-wide Schedule tasks, independently of Session activation.

package schedule

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
	timeutil "github.com/zeokeel/zeokeel/packages/util/time"
)

// ScheduleTask is the persistent task value; a delivery receipt does not
// record model execution completion.
//
// The stored member order follows the DSH version-2 schema transform: the
// record, the involved Sessions and status, the timestamps and any pending
// destination, then the destination and the delivery bookkeeping. Every
// member the schema always materializes is written, including an empty
// involved-Session list and an empty delivery history.
type ScheduleTask struct {
	// Record is the authoritative timing record.
	Record ScheduleRecord `json:"record"`
	// InvolvedSessionIDs are the Sessions told about later changes.
	InvolvedSessionIDs []string `json:"involvedSessionIds"`
	// Status is `active`, `paused`, or `ended`.
	Status string `json:"status"`
	// CreatedAt is the canonical UTC creation time, when recorded.
	CreatedAt string `json:"createdAt,omitempty"`
	// UpdatedAt is the canonical UTC time of the latest stored change, when
	// recorded.
	UpdatedAt string `json:"updatedAt,omitempty"`
	// PendingDelivery reserves the Session identity of an in-flight `new`
	// delivery.
	PendingDelivery *SchedulePendingDelivery `json:"pendingDelivery,omitempty"`
	// Target is the stored delivery destination.
	Target ScheduleTarget `json:"target"`
	// LastDelivery is the most recent acknowledged delivery.
	LastDelivery *ScheduleDeliveryReceipt `json:"lastDelivery,omitempty"`
	// DeliveryHistory is the retained saved deliveries.
	DeliveryHistory ScheduleDeliveryHistory `json:"deliveryHistory"`
}

// DefaultSessionID is the stable reservation for a task without a saved
// destination; reads never allocate or persist a Session.
func DefaultSessionID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return "session-schedule-" + hex.EncodeToString(sum[:])
}

// scheduleTaskMembers is the exact member set the version-2 row may carry.
var scheduleTaskMembers = []string{
	"record", "sessionId", "target", "involvedSessionIds", "status",
	"createdAt", "updatedAt", "lastDelivery", "deliveryHistory", "pendingDelivery",
}

// ScheduleTaskSchema is the version-2 task schema accepting version-1 rows
// (DSH `scheduleTaskSchema`).
var ScheduleTaskSchema storagedomain.Schema = storagedomain.SchemaFunc(parseScheduleTask)

// ScheduleDomain is the authoritative Host task domain: it retains its
// backend routing and envelope, and version 2 also reads version 1 without a
// startup write (DSH `scheduleDomain`).
var ScheduleDomain = storagedomain.MustDefineDomain(storagedomain.DomainSpec{
	Name:               "schedule",
	Version:            2,
	CompatibleVersions: []int{1},
	Tables: []storagedomain.TableSpec{
		{Name: "tasks", ValueSchema: ScheduleTaskSchema},
	},
})

// parseScheduleTask is the durable boundary of one stored task row.
func parseScheduleTask(raw json.RawMessage) (any, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, &ScheduleLogError{Message: "schedule task must be an object"}
	}
	for name := range fields {
		if !containsMember(scheduleTaskMembers, name) {
			return nil, logErrorf("schedule task has unexpected member %q", name)
		}
	}
	recordField, ok := fields["record"]
	if !ok {
		return nil, logErrorf("schedule task requires record")
	}
	record, err := DecodeScheduleRecord(recordField)
	if err != nil {
		return nil, err
	}
	var lastDelivery *ScheduleDeliveryReceipt
	if field, ok := fields["lastDelivery"]; ok {
		if lastDelivery, err = parseDeliveryReceipt(field); err != nil {
			return nil, err
		}
	}
	var history *ScheduleDeliveryHistory
	if field, ok := fields["deliveryHistory"]; ok {
		if history, err = parseDeliveryHistory(field); err != nil {
			return nil, err
		}
	}
	var pending *SchedulePendingDelivery
	if field, ok := fields["pendingDelivery"]; ok {
		if pending, err = parsePendingDelivery(field); err != nil {
			return nil, err
		}
	}
	status := StatusActive
	if field, ok := fields["status"]; ok {
		// A stored null is not a status: JSON unmarshalling would leave the
		// default in place and silently read the row as active.
		var decoded any
		if err := json.Unmarshal(field, &decoded); err != nil {
			return nil, logErrorf("schedule status must be a string")
		}
		text, isString := decoded.(string)
		if !isString {
			return nil, logErrorf("schedule status must be a string")
		}
		status = text
		switch status {
		case StatusActive, StatusPaused, StatusEnded, statusInactive:
		default:
			return nil, logErrorf("schedule status must be \"active\", \"paused\", \"ended\", or \"inactive\"")
		}
	}
	if status == statusInactive {
		status = StatusEnded
	}
	var createdAt, updatedAt string
	if field, ok := fields["createdAt"]; ok {
		if createdAt, err = parseStoredInstant(field); err != nil {
			return nil, err
		}
	}
	if field, ok := fields["updatedAt"]; ok {
		if updatedAt, err = parseStoredInstant(field); err != nil {
			return nil, err
		}
	}

	// A version-1 row carries `sessionId` instead of `target`.
	binding, bindingValid := "", false
	if field, ok := fields["sessionId"]; ok {
		var value any
		if err := json.Unmarshal(field, &value); err != nil {
			return nil, err
		}
		if _, savedTarget := fields["target"]; !savedTarget {
			if text, isString := value.(string); isString && text != "" {
				binding, bindingValid = text, true
			} else {
				return nil, logErrorf("A missing target requires a valid stored Session binding")
			}
		}
	}

	var target ScheduleTarget
	// The receipt-destination rule reads the destination as stored, before a
	// create-once reservation fills in its Session identity.
	savedTargetNamesSession := false
	if field, ok := fields["target"]; ok {
		if savedTargetNamesSession, err = targetNamesSession(field); err != nil {
			return nil, err
		}
		if target, err = parseTarget(field); err != nil {
			return nil, err
		}
		if target.Kind == TargetNewOnce && target.SessionID == "" {
			target.SessionID = DefaultSessionID(record.ID)
		}
	} else if bindingValid {
		target = ScheduleTarget{Kind: TargetSession, SessionID: binding}
	} else {
		target = ScheduleTarget{Kind: TargetNewOnce, SessionID: DefaultSessionID(record.ID), Create: &ScheduleSessionCreateSpec{}}
	}

	hasReceiptTarget := bindingValid
	if _, savedTarget := fields["target"]; savedTarget {
		hasReceiptTarget = target.Kind != TargetNew && savedTargetNamesSession
	}
	receipts := make([]*ScheduleDeliveryReceipt, 0, 1)
	receipts = append(receipts, lastDelivery)
	if history != nil {
		for index := range history.Records {
			receipts = append(receipts, &history.Records[index].ScheduleDeliveryReceipt)
		}
	}
	if !hasReceiptTarget {
		for _, receipt := range receipts {
			if receipt != nil && receipt.TargetSessionID == "" {
				return nil, logErrorf("A saved delivery without an existing destination must name its target Session")
			}
		}
	}
	normalize := func(receipt *ScheduleDeliveryReceipt) (*ScheduleDeliveryReceipt, error) {
		if receipt == nil {
			return nil, nil
		}
		if receipt.TargetSessionID != "" {
			return receipt, nil
		}
		if target.Kind == TargetNew {
			return nil, logErrorf("A delivery to a fresh Session must name its target Session")
		}
		normalized := *receipt
		normalized.TargetSessionID = target.SessionID
		return &normalized, nil
	}
	if lastDelivery, err = normalize(lastDelivery); err != nil {
		return nil, err
	}
	var retained ScheduleDeliveryHistory
	if history == nil {
		records := []ScheduleDeliveryRecord{}
		if lastDelivery != nil {
			records = append(records, ScheduleDeliveryRecord{ScheduleDeliveryReceipt: *lastDelivery})
		}
		retained = ScheduleDeliveryHistory{Records: records, EarlierRecordsUnavailable: true}
	} else {
		retained = *history
		for index := range retained.Records {
			normalized, err := normalize(&retained.Records[index].ScheduleDeliveryReceipt)
			if err != nil {
				return nil, err
			}
			retained.Records[index].ScheduleDeliveryReceipt = *normalized
		}
	}

	involved := []string{}
	if field, ok := fields["involvedSessionIds"]; ok {
		if err := json.Unmarshal(field, &involved); err != nil || involved == nil {
			return nil, logErrorf("schedule involvedSessionIds must be an array of Session identities")
		}
		for _, sessionID := range involved {
			if sessionID == "" {
				return nil, logErrorf("schedule involvedSessionIds entries must be non-empty")
			}
		}
	} else if target.Kind != TargetNew {
		involved = []string{target.SessionID}
	}

	// The latest saved delivery must match the stored receipt.
	if len(retained.Records) == 0 {
		if lastDelivery != nil {
			return nil, logErrorf("Last delivery must match the latest saved delivery receipt")
		}
	} else {
		latest := retained.Records[len(retained.Records)-1].ScheduleDeliveryReceipt
		if lastDelivery == nil || latest != *lastDelivery {
			return nil, logErrorf("Last delivery must match the latest saved delivery receipt")
		}
	}

	return ScheduleTask{
		Record:             record,
		InvolvedSessionIDs: involved,
		Status:             status,
		CreatedAt:          createdAt,
		UpdatedAt:          updatedAt,
		PendingDelivery:    pending,
		Target:             target,
		LastDelivery:       lastDelivery,
		DeliveryHistory:    retained,
	}, nil
}

// containsMember reports whether name is one of members.
func containsMember(members []string, name string) bool {
	for _, member := range members {
		if member == name {
			return true
		}
	}
	return false
}

// parseStoredInstant decodes one canonical millisecond UTC instant
// (z.iso.datetime({precision:3}) plus the four-digit-year refusal).
func parseStoredInstant(raw json.RawMessage) (string, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	text, ok := value.(string)
	if !ok {
		return "", logErrorf("Expected a canonical four-digit-year UTC calendar instant")
	}
	if parsed := timeutil.FourDigitYearEpoch(text); parsed.Kind != timeutil.KindAccepted {
		return "", logErrorf("Expected a canonical four-digit-year UTC calendar instant")
	}
	return text, nil
}

// parseDeliveryReceipt decodes one strict delivery receipt.
func parseDeliveryReceipt(raw json.RawMessage) (*ScheduleDeliveryReceipt, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, logErrorf("delivery receipt must be an object")
	}
	if !HasExactKeys(fields, []string{"scheduledAt", "deliveredAt", "messageId"}) &&
		!HasExactKeys(fields, []string{"scheduledAt", "deliveredAt", "messageId", "targetSessionId"}) {
		return nil, logErrorf("delivery receipt has an unexpected member set")
	}
	receipt := ScheduleDeliveryReceipt{}
	var err error
	if receipt.ScheduledAt, err = parseStoredInstant(fields["scheduledAt"]); err != nil {
		return nil, err
	}
	if receipt.DeliveredAt, err = parseStoredInstant(fields["deliveredAt"]); err != nil {
		return nil, err
	}
	if receipt.MessageID, err = parseMessageID(fields["messageId"]); err != nil {
		return nil, err
	}
	if field, ok := fields["targetSessionId"]; ok {
		if receipt.TargetSessionID, err = parseNonEmptyString(field); err != nil {
			return nil, err
		}
	}
	return &receipt, nil
}

// parseStoredBoolean decodes one stored boolean, refusing a null or any other
// shape that JSON unmarshalling would silently leave at its default.
func parseStoredBoolean(raw json.RawMessage) (bool, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, err
	}
	decoded, ok := value.(bool)
	if !ok {
		return false, logErrorf("expected a boolean")
	}
	return decoded, nil
}

// parseMessageID decodes one non-empty, unpadded message identity.
func parseMessageID(raw json.RawMessage) (string, error) {
	value, err := parseNonEmptyString(raw)
	if err != nil {
		return "", err
	}
	if jsTrim(value) != value {
		return "", logErrorf("delivery receipt messageId must be a non-empty string without surrounding whitespace")
	}
	return value, nil
}

// parseNonEmptyString decodes one non-empty string.
func parseNonEmptyString(raw json.RawMessage) (string, error) {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", err
	}
	text, ok := value.(string)
	if !ok || text == "" {
		return "", logErrorf("expected a non-empty string")
	}
	return text, nil
}

// parseDeliveryHistory decodes the retained delivery history of one task.
func parseDeliveryHistory(raw json.RawMessage) (*ScheduleDeliveryHistory, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, logErrorf("delivery history must be an object")
	}
	if !HasExactKeys(fields, []string{"records", "earlierRecordsUnavailable"}) &&
		!HasExactKeys(fields, []string{"records", "earlierRecordsUnavailable", "earlierRecordsPruned"}) {
		return nil, logErrorf("delivery history has an unexpected member set")
	}
	var records []json.RawMessage
	if err := json.Unmarshal(fields["records"], &records); err != nil || records == nil {
		return nil, logErrorf("delivery history records must be an array")
	}
	history := ScheduleDeliveryHistory{Records: make([]ScheduleDeliveryRecord, 0, len(records))}
	for _, raw := range records {
		record, err := parseDeliveryRecord(raw)
		if err != nil {
			return nil, err
		}
		history.Records = append(history.Records, record)
	}
	unavailable, err := parseStoredBoolean(fields["earlierRecordsUnavailable"])
	if err != nil {
		return nil, logErrorf("delivery history earlierRecordsUnavailable must be a boolean")
	}
	history.EarlierRecordsUnavailable = unavailable
	if field, ok := fields["earlierRecordsPruned"]; ok {
		pruned, err := parseStoredBoolean(field)
		if err != nil {
			return nil, logErrorf("delivery history earlierRecordsPruned must be a boolean")
		}
		history.EarlierRecordsPruned = pruned
	}
	seen := map[string]bool{}
	for _, record := range history.Records {
		if seen[record.MessageID] {
			return nil, logErrorf("Delivery history message identities must be unique within a task")
		}
		seen[record.MessageID] = true
	}
	return &history, nil
}

// parseDeliveryRecord decodes one saved delivery with its optional prompt.
func parseDeliveryRecord(raw json.RawMessage) (ScheduleDeliveryRecord, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return ScheduleDeliveryRecord{}, logErrorf("delivery record must be an object")
	}
	var prompt *string
	if field, ok := fields["prompt"]; ok {
		var text string
		if err := json.Unmarshal(field, &text); err != nil {
			return ScheduleDeliveryRecord{}, logErrorf("delivery record prompt must be a string")
		}
		prompt = &text
	}
	delete(fields, "prompt")
	encoded, err := json.Marshal(rawObject(fields))
	if err != nil {
		return ScheduleDeliveryRecord{}, err
	}
	receipt, err := parseDeliveryReceipt(encoded)
	if err != nil {
		return ScheduleDeliveryRecord{}, err
	}
	return ScheduleDeliveryRecord{ScheduleDeliveryReceipt: *receipt, Prompt: prompt}, nil
}

// targetNamesSession reports whether a stored destination carries a Session
// identity of its own.
func targetNamesSession(raw json.RawMessage) (bool, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return false, logErrorf("schedule target must be an object")
	}
	_, present := object["sessionId"]
	return present, nil
}

// parseTarget decodes one stored destination.
func parseTarget(raw json.RawMessage) (ScheduleTarget, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return ScheduleTarget{}, logErrorf("schedule target must be an object")
	}
	target := ScheduleTarget{}
	if err := json.Unmarshal(object["kind"], &target.Kind); err != nil {
		return ScheduleTarget{}, logErrorf("schedule target kind must be a string")
	}
	allowed := []string{"kind", "sessionId", "create"}
	switch target.Kind {
	case TargetSession:
		if _, ok := object["sessionId"]; !ok {
			return ScheduleTarget{}, logErrorf("schedule target has an unexpected member set")
		}
	case TargetNewOnce, TargetNew:
	default:
		return ScheduleTarget{}, logErrorf("schedule target kind must be \"session\", \"new_once\", or \"new\"")
	}
	for name := range object {
		if !containsMember(allowed, name) {
			return ScheduleTarget{}, logErrorf("schedule target has an unexpected member set")
		}
	}
	if target.Kind == TargetNewOnce || target.Kind == TargetNew {
		if target.Kind == TargetNew {
			if _, ok := object["sessionId"]; ok {
				return ScheduleTarget{}, logErrorf("schedule target has an unexpected member set")
			}
		}
		target.Create = &ScheduleSessionCreateSpec{}
	}
	if field, ok := object["sessionId"]; ok {
		sessionID, err := parseNonEmptyString(field)
		if err != nil {
			return ScheduleTarget{}, err
		}
		target.SessionID = sessionID
	}
	if field, ok := object["create"]; ok {
		create, err := parseCreateSpec(field)
		if err != nil {
			return ScheduleTarget{}, err
		}
		target.Create = create
	}
	return target, nil
}

// parseCreateSpec decodes the Session creation values of a target.
func parseCreateSpec(raw json.RawMessage) (*ScheduleSessionCreateSpec, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return nil, logErrorf("schedule target create must be an object")
	}
	for name := range object {
		if name != "cwd" && name != "agentPreset" {
			return nil, logErrorf("schedule target create has an unexpected member set")
		}
	}
	spec := &ScheduleSessionCreateSpec{}
	for name, target := range map[string]**string{"cwd": &spec.Cwd, "agentPreset": &spec.AgentPreset} {
		if field, ok := object[name]; ok {
			text, err := parseNonEmptyString(field)
			if err != nil {
				return nil, err
			}
			*target = &text
		}
	}
	return spec, nil
}

// parsePendingDelivery decodes one reserved Session identity.
func parsePendingDelivery(raw json.RawMessage) (*SchedulePendingDelivery, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return nil, logErrorf("schedule pendingDelivery must be an object")
	}
	if !HasExactKeys(object, []string{"targetSessionId"}) {
		return nil, logErrorf("schedule pendingDelivery has an unexpected member set")
	}
	sessionID, err := parseNonEmptyString(object["targetSessionId"])
	if err != nil {
		return nil, err
	}
	return &SchedulePendingDelivery{TargetSessionID: sessionID}, nil
}

// rawObject rebuilds an object from raw members (map order is not
// significant to the re-parse).
func rawObject(fields map[string]json.RawMessage) map[string]json.RawMessage { return fields }
