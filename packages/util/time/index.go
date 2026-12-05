// Port of DSH packages/util/time/src/index.ts.
//
// Time vocabulary shared by the boundaries that accept a caller's zone or a
// wall-clock selector, elapsed span, or bounded Cron/RRULE recurrence. The
// re-exports of index.ts are this package's exported identifiers; the one
// function index.ts defines itself lives here.

package time

// CanonicalClientTimeZone validates and canonicalizes one caller-supplied IANA
// zone at a wire boundary. The canonical name is what a later reader needs: a
// zone identity is stored on durable records and resolved again by another
// process, so an alias accepted here would not compare equal to the zone a
// reader derives. The boolean is false when the name is unusable.
func CanonicalClientTimeZone(value string) (string, bool) {
	resolved := CanonicalizeTimeZone(value)
	if resolved.Kind != KindAccepted {
		return "", false
	}
	return resolved.TimeZone, true
}
