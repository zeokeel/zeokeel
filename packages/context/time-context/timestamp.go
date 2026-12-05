// Port of DSH src/timestamp.ts: ISO-shaped time-context timestamp formatting.

package timecontext

import (
	"fmt"
	stdtime "time"
)

// TimestampFormatter is the exact formatter used by durable time-context
// readings (DSH `Intl.DateTimeFormat('en-US', {..., timeZoneName:
// 'longOffset'})`): numeric local fields and a long numeric offset.
type TimestampFormatter struct {
	location *stdtime.Location
}

// formatOffset renders an Intl `longOffset` zone name without its `GMT`
// prefix: `+00:00` for zero (DSH replaces `GMT` by `GMT+00:00`), `±HH:MM`,
// or `±HH:MM:SS` for an offset with seconds.
func formatOffset(seconds int) string {
	if seconds == 0 {
		return "+00:00"
	}
	sign := "+"
	if seconds < 0 {
		sign = "-"
		seconds = -seconds
	}
	text := fmt.Sprintf("%s%02d:%02d", sign, seconds/3600, seconds/60%60)
	if seconds%60 != 0 {
		text += fmt.Sprintf(":%02d", seconds%60)
	}
	return text
}

// FormatTimestamp formats an epoch millisecond value as an ISO-shaped
// timestamp with offset and IANA zone (DSH formatTimestamp).
func FormatTimestamp(now int64, formatter *TimestampFormatter, timeZone string) string {
	t := stdtime.UnixMilli(now).In(formatter.location)
	_, offset := t.Zone()
	return fmt.Sprintf("%04d-%02d-%02dT%02d:%02d:%02d%s[%s]",
		t.Year(), int(t.Month()), t.Day(), t.Hour(), t.Minute(), t.Second(), formatOffset(offset), timeZone)
}
