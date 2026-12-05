// Port of DSH packages/util/time/src/recurrence.ts.
//
// Bounded calendar recurrence shared by consumers of Cron and RRULE.

package time

// RecurrenceOccurrence is the latest admitted occurrence and the first future
// occurrence, if one exists.
type RecurrenceOccurrence struct {
	// OccurrenceAt is the latest due UTC occurrence, never before the committed
	// lower bound.
	OccurrenceAt string `json:"occurrenceAt"`
	// NextScheduledAt is the first strictly future UTC occurrence; empty at
	// exhaustion (DSH omits the field).
	NextScheduledAt string `json:"nextScheduledAt,omitempty"`
}

// RecurrenceRejection says why recurrence content cannot be evaluated by the
// bounded engine.
type RecurrenceRejection string

// Recurrence rejections.
const (
	RecurrenceSyntax   RecurrenceRejection = "syntax"
	RecurrenceTimeZone RecurrenceRejection = "time_zone"
	RecurrenceDensity  RecurrenceRejection = "density"
)

// RecurrenceResult is a parsed recurrence or its validation reason; it carries
// no consumer-specific error codes. Kind is KindAccepted with Rule, or
// KindRejected with Reason, Detail, and an optional Cause.
type RecurrenceResult[T any] struct {
	Kind   string              `json:"kind"`
	Rule   T                   `json:"-"`
	Reason RecurrenceRejection `json:"reason,omitempty"`
	Detail string              `json:"detail,omitempty"`
	Cause  any                 `json:"-"`
}

// recurrenceInputError is the internal validation failure, contained by the
// public parsers (DSH RecurrenceInputError). Parsers raise it with panic.
type recurrenceInputError struct {
	reason  RecurrenceRejection
	message string
	cause   any
}

func (e *recurrenceInputError) Error() string { return e.message }

func inputError(reason RecurrenceRejection, message string) *recurrenceInputError {
	return &recurrenceInputError{reason: reason, message: message}
}

// parseRecurrence contains recurrence validation failures while preserving
// unexpected implementation failures: a panic with *recurrenceInputError
// becomes a rejection, any other panic propagates.
func parseRecurrence[T any](parse func() T) (result RecurrenceResult[T]) {
	defer func() {
		recovered := recover()
		if recovered == nil {
			return
		}
		failure, ok := recovered.(*recurrenceInputError)
		if !ok {
			panic(recovered)
		}
		result = RecurrenceResult[T]{Kind: KindRejected, Reason: failure.reason, Detail: failure.message, Cause: failure.cause}
	}()
	return RecurrenceResult[T]{Kind: KindAccepted, Rule: parse()}
}

// recurrenceDecision validates the explicit decision and its committed lower
// bound before calendar arithmetic, answering the committed epoch.
func recurrenceDecision(scheduledAt string, acceptedAt int64) (int64, error) {
	savedTarget := FourDigitYearEpoch(scheduledAt)
	if !IsFourDigitYearInstant(acceptedAt) || savedTarget.Kind == KindRejected || acceptedAt < savedTarget.Epoch {
		return 0, &RangeError{Message: "Recurrence decision must be representable and at or after its committed target"}
	}
	return savedTarget.Epoch, nil
}
