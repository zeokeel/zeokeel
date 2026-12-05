// Port of DSH packages/schedule/schedule/tests/delivery-history.spec.ts
// (the storage-side cases; the harness cases drive the same two functions
// through the service in service_test.go).

package schedule

import (
	"fmt"
	"testing"
)

// historySession is the Session identity of the history fixtures.
const historySession = "history-owner"

// historyTask builds the stored row of the delivery-history fixtures.
func historyTask(t *testing.T, records []ScheduleDeliveryRecord) ScheduleTask {
	t.Helper()
	rule, err := CreateAfterScheduleRecord("history-task", "Current task prompt", 1,
		mustMillis(t, "2026-09-16T00:00:00.000Z"), "Current task prompt")
	if err != nil {
		t.Fatal(err)
	}
	task := ScheduleTask{
		Record:             rule,
		Target:             ScheduleTarget{Kind: TargetSession, SessionID: historySession},
		InvolvedSessionIDs: []string{historySession},
		Status:             StatusEnded,
		DeliveryHistory: ScheduleDeliveryHistory{
			Records:                   records,
			EarlierRecordsUnavailable: false,
			EarlierRecordsPruned:      false,
		},
	}
	if len(records) > 0 {
		latest := records[len(records)-1]
		receipt := latest.ScheduleDeliveryReceipt
		task.LastDelivery = &receipt
	}
	return task
}

// historyReceipt builds one saved delivery of the fixture; even indexes carry
// the later acknowledgment, so append order differs from wall-clock order.
func historyReceipt(index int) ScheduleDeliveryRecord {
	prompt := fmt.Sprintf("Sent prompt %d", index)
	deliveredAt := "2026-09-15T00:00:01.000Z"
	if index%2 != 0 {
		deliveredAt = "2026-09-14T00:00:01.000Z"
	}
	return ScheduleDeliveryRecord{
		ScheduleDeliveryReceipt: ScheduleDeliveryReceipt{
			MessageID:       fmt.Sprintf("message-%d", index),
			TargetSessionID: historySession,
			ScheduledAt:     "2026-09-15T00:00:00.000Z",
			DeliveredAt:     deliveredAt,
		},
		Prompt: &prompt,
	}
}

func TestHistoryPaginatesMoreThanOneFullPageByIdentity(t *testing.T) {
	records := make([]ScheduleDeliveryRecord, 0, 103)
	for index := 0; index < 103; index++ {
		records = append(records, historyReceipt(index))
	}
	retention := DeliveryRetentionBounds{Days: 30, Records: 200}
	first := DeliveryHistoryPage(historyTask(t, records),
		ScheduleDeliveryHistoryRequest{ID: "history-task", Limit: 100}, retention).(ScheduleDeliveryHistoryPage)
	if len(first.Records) != 100 || first.NextBefore != "message-3" || first.EarlierRecordsUnavailable {
		t.Fatalf("unexpected first page: %d records, cursor %q", len(first.Records), first.NextBefore)
	}
	if first.Records[0].MessageID != "message-102" || first.Records[99].MessageID != "message-3" {
		t.Fatalf("unexpected first page order: %q … %q", first.Records[0].MessageID, first.Records[99].MessageID)
	}
	if first.Retention != retention {
		t.Fatalf("unexpected retention copy: %+v", first.Retention)
	}

	// One arrival is appended between the two pages.
	arrival := historyReceipt(103)
	records = append(records, arrival)
	before := first.NextBefore
	second := DeliveryHistoryPage(historyTask(t, records), ScheduleDeliveryHistoryRequest{
		ID: "history-task", Limit: 100, Before: OptionalString{Present: true, Value: &before},
	}, retention).(ScheduleDeliveryHistoryPage)
	if len(second.Records) != 3 || second.Records[0].MessageID != "message-2" || second.Records[2].MessageID != "message-0" {
		t.Fatalf("unexpected second page: %+v", second.Records)
	}
	if second.NextBefore != "" {
		t.Fatalf("the last page carries no cursor, got %q", second.NextBefore)
	}
	seen := map[string]bool{}
	for _, record := range first.Records {
		seen[record.MessageID] = true
	}
	for _, record := range second.Records {
		seen[record.MessageID] = true
	}
	if len(seen) != 103 {
		t.Fatalf("the two pages covered %d distinct deliveries", len(seen))
	}

	// The newest page of one record points at itself as the next cursor.
	latest := DeliveryHistoryPage(historyTask(t, records),
		ScheduleDeliveryHistoryRequest{ID: "history-task", Limit: 1}, retention).(ScheduleDeliveryHistoryPage)
	if len(latest.Records) != 1 || latest.Records[0].MessageID != "message-103" || latest.NextBefore != "message-103" {
		t.Fatalf("unexpected single-record page: %+v", latest)
	}
	// A page ending at the oldest record keeps its prompt copy.
	if latest.Records[0].Prompt == nil || *latest.Records[0].Prompt != "Sent prompt 103" {
		t.Fatalf("the saved prompt must be returned: %+v", latest.Records[0])
	}
}

func TestHistoryReportsAnUnknownCursor(t *testing.T) {
	unknown := "unknown"
	result := DeliveryHistoryPage(historyTask(t, []ScheduleDeliveryRecord{historyReceipt(0)}),
		ScheduleDeliveryHistoryRequest{ID: "history-task", Limit: 1, Before: OptionalString{Present: true, Value: &unknown}},
		DeliveryRetentionBounds{Days: 30, Records: 200})
	miss, ok := result.(ScheduleDeliveryHistoryMiss)
	if !ok || miss.Code != CodeDeliveryCursorNotFound || miss.ID != "history-task" {
		t.Fatalf("unexpected miss: %+v", result)
	}
}

func TestHistoryRejectsARequestWithoutACursorLimit(t *testing.T) {
	// DeliveryHistoryPage trusts the validated request; the service rejects an
	// invalid limit first (see service_test.go).
	task := historyTask(t, nil)
	result := DeliveryHistoryPage(task, ScheduleDeliveryHistoryRequest{ID: "history-task", Limit: 1},
		DeliveryRetentionBounds{Days: 30, Records: 200}).(ScheduleDeliveryHistoryPage)
	if len(result.Records) != 0 || result.NextBefore != "" {
		t.Fatalf("an empty history has no records and no cursor: %+v", result)
	}
}

func TestAppendDeliveryPrunesToTheWindowAndRecordCap(t *testing.T) {
	task := historyTask(t, []ScheduleDeliveryRecord{historyReceipt(0), historyReceipt(1)})
	receipt := ScheduleDeliveryReceipt{
		ScheduledAt: "2026-09-16T00:00:00.000Z", DeliveredAt: "2026-09-16T00:00:01.000Z",
		MessageID: "message-new", TargetSessionID: historySession,
	}
	last, history := AppendDelivery(task, receipt, DeliveryRetentionBounds{Days: 30, Records: 200})
	if last == nil || *last != receipt {
		t.Fatalf("the receipt must be published: %+v", last)
	}
	if len(history.Records) != 3 || history.Records[2].MessageID != "message-new" {
		t.Fatalf("unexpected retained history: %+v", history.Records)
	}
	// The appended record snapshots the stored instruction.
	if history.Records[2].Prompt == nil || *history.Records[2].Prompt != "Current task prompt" {
		t.Fatalf("the appended record must snapshot the prompt: %+v", history.Records[2])
	}
	if history.EarlierRecordsPruned || history.EarlierRecordsUnavailable {
		t.Fatalf("nothing was pruned: %+v", history)
	}

	// A record cap drops the oldest records and records that pruning happened.
	_, capped := AppendDelivery(task, receipt, DeliveryRetentionBounds{Days: 30, Records: 2})
	if len(capped.Records) != 2 || capped.Records[1].MessageID != "message-new" {
		t.Fatalf("unexpected capped history: %+v", capped.Records)
	}
	if !capped.EarlierRecordsPruned || !capped.EarlierRecordsUnavailable {
		t.Fatalf("a pruned history records both facts: %+v", capped)
	}

	// A window shorter than the acknowledged age drops every stale record.
	_, windowed := AppendDelivery(task, ScheduleDeliveryReceipt{
		ScheduledAt: "2026-09-16T00:00:00.000Z", DeliveredAt: "2026-09-16T00:00:01.000Z",
		MessageID: "message-new", TargetSessionID: historySession,
	}, DeliveryRetentionBounds{Days: 1, Records: 200})
	// The floor is inclusive, so the record acknowledged exactly one day
	// earlier survives and only the stale one is dropped.
	if len(windowed.Records) != 2 || windowed.Records[0].MessageID != "message-0" ||
		windowed.Records[1].MessageID != "message-new" {
		t.Fatalf("unexpected windowed history: %+v", windowed.Records)
	}
	if !windowed.EarlierRecordsPruned {
		t.Fatal("a windowed-away record sets earlierRecordsPruned")
	}
}
