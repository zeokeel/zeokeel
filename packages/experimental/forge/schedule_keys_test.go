// Unit coverage for src/schedule.ts and src/keys.ts.

package forge

import "testing"

func TestNextPollDelayChoosesTheCadenceAfterAStatus(t *testing.T) {
	intervals := PollIntervals{ActiveIntervalMs: 1_000, IdleIntervalMs: 4_000, MaxBackoffMs: 16_000}
	base := snapshot(ref(1)).Brief()
	cases := []struct {
		label         string
		status        ChangeRequestBrief
		unknownBefore bool
		want          int64
		polls         bool
	}{
		{"merged stops", ChangeRequestBrief{State: StateMerged, Mergeability: Mergeable, ChecksRollup: RollupSuccess}, false, 0, false},
		{"closed idles", ChangeRequestBrief{State: StateClosed, Mergeability: Mergeable, ChecksRollup: RollupSuccess}, false, 4_000, true},
		{"pending checks", ChangeRequestBrief{State: StateOpen, Mergeability: Mergeable, ChecksRollup: RollupPending}, false, 1_000, true},
		{"unknown mergeability once", ChangeRequestBrief{State: StateOpen, Mergeability: Unknown, ChecksRollup: RollupSuccess}, false, 1_000, true},
		{"unknown again", ChangeRequestBrief{State: StateOpen, Mergeability: Unknown, ChecksRollup: RollupSuccess}, true, 4_000, true},
		{"settled idles", base, false, 4_000, true},
	}
	for _, entry := range cases {
		delay, polls := NextPollDelay(entry.status, intervals, entry.unknownBefore)
		if delay != entry.want || polls != entry.polls {
			t.Fatalf("%s: got (%d,%v) want (%d,%v)", entry.label, delay, polls, entry.want, entry.polls)
		}
	}
}

func TestBackoffDelayDoublesUpToTheCap(t *testing.T) {
	intervals := PollIntervals{ActiveIntervalMs: 1_000, IdleIntervalMs: 4_000, MaxBackoffMs: 16_000}
	cases := map[int]int64{1: 2_000, 2: 4_000, 3: 8_000, 4: 16_000, 5: 16_000, 60: 16_000}
	for failures, want := range cases {
		if got := BackoffDelay(failures, intervals); got != want {
			t.Fatalf("%d failures: got %d want %d", failures, got, want)
		}
	}
}

func TestChangeRequestKeyLowercasesEveryIdentityPart(t *testing.T) {
	key := ChangeRequestKeyOf(ChangeRequestRef{Repository: ForgeRepository{
		Forge: "GitHub", Host: "GitHub.COM", Owner: "Octo", Name: "Demo",
	}, Number: 12})
	if string(key) != "github:github.com/octo/demo#12" {
		t.Fatalf("got %q", key)
	}
}
