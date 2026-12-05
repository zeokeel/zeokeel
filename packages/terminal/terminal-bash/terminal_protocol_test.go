// Tests the minimal terminal-query responder against the published
// @xterm/headless terminal DSH feeds in src/session.ts.
//
// The expectations are not hand-written: testdata/xterm-queries.json is
// recorded from the published npm package by
// tools/dshgolden/terminal-queries.mjs, so every reply string here is the
// byte sequence xterm 6.0.0 emits for the same chunk sequence.

package terminalbash

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type queryScenario struct {
	Name    string     `json:"name"`
	Cols    int        `json:"cols"`
	Rows    int        `json:"rows"`
	Chunks  []string   `json:"chunks"`
	Replies [][]string `json:"replies"`
}

type queryGolden struct {
	XtermVersion string          `json:"xtermVersion"`
	Scenarios    []queryScenario `json:"scenarios"`
}

func loadQueryGolden(t *testing.T) queryGolden {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "xterm-queries.json"))
	if err != nil {
		t.Fatalf("read golden: %v (regenerate with node tools/dshgolden/terminal-queries.mjs)", err)
	}
	var golden queryGolden
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatalf("parse golden: %v", err)
	}
	if len(golden.Scenarios) == 0 {
		t.Fatal("golden has no scenarios")
	}
	return golden
}

// TestResponderMatchesXterm replays every recorded scenario and compares the
// replies chunk by chunk.
func TestResponderMatchesXterm(t *testing.T) {
	golden := loadQueryGolden(t)
	for _, scenario := range golden.Scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			var replies []string
			responder := newTerminalQueryResponder(scenario.Cols, scenario.Rows, func(reply string) {
				replies = append(replies, reply)
			})
			for index, chunk := range scenario.Chunks {
				replies = nil
				responder.Write(chunk)
				want := scenario.Replies[index]
				if len(replies) != len(want) {
					t.Fatalf("chunk %d %q: replies %q, want %q", index, chunk, replies, want)
				}
				for i := range want {
					if replies[i] != want[i] {
						t.Fatalf("chunk %d %q: reply %d is %q, want %q", index, chunk, i, replies[i], want[i])
					}
				}
			}
		})
	}
}

// TestResponderAnswersTheSessionQueries pins the queries the send lifecycle
// depends on: a cursor-position report at the prompt column and the device
// attributes a shell or full-screen program asks for.
func TestResponderAnswersTheSessionQueries(t *testing.T) {
	var replies []string
	responder := newTerminalQueryResponder(80, 24, func(reply string) {
		replies = append(replies, reply)
	})
	responder.Write("dsh> \x1b[6n")
	responder.Write("\x1b[c\x1b[>c")
	want := []string{"\x1b[1;6R", "\x1b[?1;2c", "\x1b[>0;276;0c"}
	if len(replies) != len(want) {
		t.Fatalf("replies %q, want %q", replies, want)
	}
	for i := range want {
		if replies[i] != want[i] {
			t.Fatalf("reply %d is %q, want %q", i, replies[i], want[i])
		}
	}
}

// TestResponderKeepsSplitQueriesAcrossChunks covers a chunk boundary inside
// the escape sequence, which a PTY read easily produces.
func TestResponderKeepsSplitQueriesAcrossChunks(t *testing.T) {
	var replies []string
	responder := newTerminalQueryResponder(80, 24, func(reply string) {
		replies = append(replies, reply)
	})
	for _, chunk := range []string{"prompt\x1b", "[", "6", "n"} {
		responder.Write(chunk)
	}
	if len(replies) != 1 || replies[0] != "\x1b[1;7R" {
		t.Fatalf("replies %q", replies)
	}
}
