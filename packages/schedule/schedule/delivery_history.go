// Port of DSH packages/schedule/schedule/src/delivery-history.ts.
//
// Saved delivery retention and identity-based pagination without Session
// reads.

package schedule

import (
	"math"
)

// dayMilliseconds is one day, the unit the retention window is stated in.
const dayMilliseconds = 86400000

// AppendDelivery prepares one real inbox acknowledgment for the same task
// write as its status and target.
//
// It prunes to the configured window and record cap here, on the only write
// path, so a task record does not grow with every acknowledgment.
func AppendDelivery(task ScheduleTask, receipt ScheduleDeliveryReceipt, bounds DeliveryRetentionBounds) (
	*ScheduleDeliveryReceipt, ScheduleDeliveryHistory,
) {
	appended := make([]ScheduleDeliveryRecord, 0, len(task.DeliveryHistory.Records)+1)
	appended = append(appended, task.DeliveryHistory.Records...)
	prompt := task.Record.Prompt
	appended = append(appended, ScheduleDeliveryRecord{ScheduleDeliveryReceipt: receipt, Prompt: &prompt})
	deliveredAt, _ := parseInstantMillis(receipt.DeliveredAt)
	floor := float64(deliveredAt) - bounds.Days*dayMilliseconds
	retained := make([]ScheduleDeliveryRecord, 0, len(appended))
	for _, record := range appended {
		at, _ := parseInstantMillis(record.DeliveredAt)
		if float64(at) >= floor {
			retained = append(retained, record)
		}
	}
	// `slice(-records)` keeps the newest records; a zero cap keeps them all.
	if records := int(bounds.Records); records > 0 && len(retained) > records {
		retained = retained[len(retained)-records:]
	}
	pruned := len(retained) != len(appended)
	history := task.DeliveryHistory
	history.Records = retained
	history.EarlierRecordsUnavailable = history.EarlierRecordsUnavailable || pruned
	history.EarlierRecordsPruned = history.EarlierRecordsPruned || pruned
	last := receipt
	return &last, history
}

// DeliveryHistoryPage reads one newest-first page in append order,
// independent of wall-clock ordering.
func DeliveryHistoryPage(task ScheduleTask, request ScheduleDeliveryHistoryRequest, retention DeliveryRetentionBounds) any {
	history := task.DeliveryHistory
	end := len(history.Records)
	if request.Before.Present && request.Before.Value != nil {
		end = -1
		for index, record := range history.Records {
			if record.MessageID == *request.Before.Value {
				end = index
				break
			}
		}
	}
	if end == -1 {
		return ScheduleDeliveryHistoryMiss{ID: request.ID, Code: CodeDeliveryCursorNotFound}
	}
	start := int(math.Max(0, float64(end)-request.Limit))
	page := make([]ScheduleDeliveryRecord, 0, end-start)
	for index := end - 1; index >= start; index-- {
		record := history.Records[index]
		if record.Prompt != nil {
			prompt := *record.Prompt
			record.Prompt = &prompt
		}
		page = append(page, record)
	}
	result := ScheduleDeliveryHistoryPage{
		ID:                        request.ID,
		Records:                   page,
		EarlierRecordsUnavailable: history.EarlierRecordsUnavailable,
		EarlierRecordsPruned:      history.EarlierRecordsPruned,
		Retention:                 retention,
	}
	if len(page) > 0 && start > 0 {
		result.NextBefore = page[len(page)-1].MessageID
	}
	return result
}
