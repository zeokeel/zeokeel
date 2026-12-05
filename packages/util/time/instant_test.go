// Port of DSH packages/util/time/tests/instant.spec.ts and tests/time.spec.ts.

package time

import (
	"errors"
	"testing"
)

func TestParseLocalCalendar(t *testing.T) {
	got := ParseLocalCalendar("2026-03-08", "02:30:00")
	if got.Kind != KindAccepted || *got.Time != (LocalCalendarTime{2026, 3, 8, 2, 30, 0, 0}) {
		t.Fatalf("exact fields: %+v", got)
	}
	for text, want := range map[string]int{"02:30:00.5": 500, "02:30:00.25": 250} {
		got := ParseLocalCalendar("2026-03-08", text)
		if got.Kind != KindAccepted || got.Time.Millisecond != want {
			t.Fatalf("fraction %s: %+v", text, got)
		}
	}
	for _, c := range []struct {
		date, clock string
		reason      LocalCalendarRejection
	}{
		{"2026-3-08", "02:30:00", LocalCalendarMalformed},
		{"2026-03-08", "2:30:00", LocalCalendarMalformed},
		{"2026-03-08", "02:30:00.1234", LocalCalendarMalformed},
		{"0000-03-08", "02:30:00", LocalCalendarOutOfRange},
		{"2026-03-08", "24:00:00", LocalCalendarOutOfRange},
		{"2026-03-08", "02:60:00", LocalCalendarOutOfRange},
		{"2026-03-08", "02:30:60", LocalCalendarOutOfRange},
		{"2026-02-30", "02:30:00", LocalCalendarNotACalendarDate},
		{"2025-02-29", "02:30:00", LocalCalendarNotACalendarDate},
	} {
		got := ParseLocalCalendar(c.date, c.clock)
		if got.Kind != KindRejected || got.Reason != c.reason || got.Time != nil {
			t.Fatalf("%s %s: %+v, want %s", c.date, c.clock, got, c.reason)
		}
	}
	eq(t, "leap day", ParseLocalCalendar("2024-02-29", "02:30:00").Kind, KindAccepted)
}

func TestParseOffsetInstant(t *testing.T) {
	wall := ms(t, "2026-03-08T02:30:00.000Z")
	for text, want := range map[string]int64{
		"2026-03-08T02:30:00Z":      wall,
		"2026-03-08T02:30:00+08:00": wall - 8*3_600_000,
		"2026-03-08T02:30:00-05:30": wall + 5.5*3_600_000,
		"2026-03-08T02:30:00.5Z":    wall + 500,
		"2026-03-08T02:30:00.25Z":   wall + 250,
		"2026-03-08T02:30:00+00:00": wall,
	} {
		eq(t, text, ParseOffsetInstant(text), InstantResult{Kind: KindAccepted, Epoch: want})
	}
	for _, text := range []string{
		"2026-03-08T02:30:00", "2026-03-08 02:30:00Z", "2026-03-08T02:30Z", "2026-03-08T02:30:00.1234Z", "2026-3-08T02:30:00Z",
	} {
		eq(t, text, ParseOffsetInstant(text), instantRejected(InstantNotRFC3339))
	}
	for text, reason := range map[string]InstantRejection{
		"0000-03-08T02:30:00Z":      InstantOutOfRange,
		"2026-03-08T24:30:00Z":      InstantOutOfRange,
		"2026-03-08T02:60:00Z":      InstantOutOfRange,
		"2026-03-08T02:30:60Z":      InstantOutOfRange,
		"2026-02-30T02:30:00Z":      InstantNotACalendarDate,
		"2026-03-08T02:30:00+24:00": InstantInvalidNumericOffset,
		"2026-03-08T02:30:00+08:60": InstantInvalidNumericOffset,
		"2026-03-08T02:30:00-00:00": InstantInvalidNumericOffset,
	} {
		eq(t, text, ParseOffsetInstant(text), instantRejected(reason))
	}
}

func TestFourDigitYearEpoch(t *testing.T) {
	eq(t, "2026", FourDigitYearEpoch("2026-03-08T02:30:00.000Z"), InstantResult{Kind: KindAccepted, Epoch: ms(t, "2026-03-08T02:30:00.000Z")})
	eq(t, "min", FourDigitYearEpoch("0001-01-01T00:00:00.000Z"), InstantResult{Kind: KindAccepted, Epoch: MinFourDigitYearMS})
	eq(t, "max", FourDigitYearEpoch("9999-12-31T23:59:59.999Z"), InstantResult{Kind: KindAccepted, Epoch: MaxFourDigitYearMS})
	for _, text := range []string{
		"2026-03-08T02:30:00Z", "2026-03-08T02:30:00.000+00:00", "2026-03-08T02:30:00.00Z", "0000-01-01T00:00:00.000Z",
		"2026-3-08T02:30:00.000Z",
	} {
		eq(t, text, FourDigitYearEpoch(text), instantRejected(InstantNotRFC3339))
	}
	eq(t, "feb 30", FourDigitYearEpoch("2026-02-30T02:30:00.000Z"), instantRejected(InstantNotACalendarDate))
}

func TestFourDigitYearRange(t *testing.T) {
	eq(t, "min", IsFourDigitYearInstant(MinFourDigitYearMS), true)
	eq(t, "max", IsFourDigitYearInstant(MaxFourDigitYearMS), true)
	eq(t, "below", IsFourDigitYearInstant(MinFourDigitYearMS-1), false)
	eq(t, "above", IsFourDigitYearInstant(MaxFourDigitYearMS+1), false)
	text, ok := FormatFourDigitYearInstant(MinFourDigitYearMS)
	eq(t, "format min", text+map[bool]string{true: "", false: "!"}[ok], "0001-01-01T00:00:00.000Z")
	text, _ = FormatFourDigitYearInstant(MaxFourDigitYearMS)
	eq(t, "format max", text, "9999-12-31T23:59:59.999Z")
	for _, epoch := range []int64{MinFourDigitYearMS - 1, MaxFourDigitYearMS + 1} {
		if _, ok := FormatFourDigitYearInstant(epoch); ok {
			t.Fatalf("formatted %d", epoch)
		}
	}
}

func TestCanonicalizeTimeZone(t *testing.T) {
	eq(t, "UTC", CanonicalizeTimeZone("UTC"), TimeZoneResult{Kind: KindAccepted, TimeZone: "UTC"})
	eq(t, "US/Eastern", CanonicalizeTimeZone("US/Eastern"), TimeZoneResult{Kind: KindAccepted, TimeZone: "America/New_York"})
	eq(t, "NY", CanonicalizeTimeZone("America/New_York"), TimeZoneResult{Kind: KindAccepted, TimeZone: "America/New_York"})
	for value, reason := range map[string]TimeZoneRejection{
		"": TimeZoneBlank, " UTC": TimeZonePadded, "UTC ": TimeZonePadded, "Asia": TimeZoneNotAreaLocation,
		"GMT+8": TimeZoneNotAreaLocation, "utc": TimeZoneNotAreaLocation,
	} {
		eq(t, value, CanonicalizeTimeZone(value), zoneRejected(reason))
	}
	unsupported := CanonicalizeTimeZone("Not/A_Real_Zone")
	eq(t, "unsupported", unsupported.Reason, TimeZoneUnsupported)
	var rangeError *RangeError
	if !errors.As(unsupported.Cause, &rangeError) {
		t.Fatalf("cause %v", unsupported.Cause)
	}
}

func TestEveryICUZoneLoads(t *testing.T) {
	for alias, canonical := range icuTimeZones {
		if _, err := loadLocation(canonical); err != nil {
			t.Errorf("%s -> %s: %v", alias, canonical, err)
		}
	}
}

func TestResolveLocalInstant(t *testing.T) {
	local := func(hour, minute int) LocalCalendarTime {
		return LocalCalendarTime{Year: 2026, Month: 3, Day: 8, Hour: hour, Minute: minute}
	}
	resolve := func(value LocalCalendarTime, zone string) string {
		epoch, ok, err := ResolveLocalInstant(value, zone)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return ""
		}
		return isoString(epoch)
	}
	eq(t, "once", resolve(local(12, 0), "America/New_York"), "2026-03-08T16:00:00.000Z")
	eq(t, "gap", resolve(local(2, 30), "America/New_York"), "")
	overlap := local(1, 30)
	overlap.Month, overlap.Day = 11, 1
	eq(t, "overlap", resolve(overlap, "America/New_York"), "2026-11-01T05:30:00.000Z")
	eq(t, "utc", resolve(local(2, 30), "UTC"), "2026-03-08T02:30:00.000Z")
	if _, _, err := ResolveLocalInstant(local(2, 30), "Not/A_Zone"); err == nil {
		t.Fatal("unknown zone resolved")
	}
	if _, _, err := ResolveLocalInstant(LocalCalendarTime{Year: 2026, Month: 2, Day: 30}, "UTC"); err == nil {
		t.Fatal("February 30 resolved")
	}
}

// Port of tests/time.spec.ts.
func TestCanonicalClientTimeZone(t *testing.T) {
	for _, zone := range []string{"UTC", "Asia/Shanghai", "Europe/London"} {
		got, ok := CanonicalClientTimeZone(zone)
		eq(t, zone, got, zone)
		eq(t, zone, ok, true)
	}
	canonical, _ := CanonicalClientTimeZone("Asia/Chongqing")
	if canonical == "Asia/Chongqing" || canonical == "" {
		t.Fatalf("alias survived: %q", canonical)
	}
	again, _ := CanonicalClientTimeZone(canonical)
	eq(t, "idempotent", again, canonical)
	for _, value := range []string{"", " ", " UTC", "UTC ", "CST", "GMT+8", "Asia", "utc", "Not/A_Real_Zone"} {
		if _, ok := CanonicalClientTimeZone(value); ok {
			t.Fatalf("accepted %q", value)
		}
	}
}
