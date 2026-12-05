// Go-only: decodes DSH's recorded v4 snapshot events into the generated typed
// envelopes and checks the typed form re-encodes to the same JSON value.

package v4events

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func TestTypedEventsRoundTripDSHSnapshots(t *testing.T) {
	files, err := filepath.Glob("testdata/snapshots/*.jsonl")
	if err != nil || len(files) == 0 {
		t.Fatal("no snapshots", err)
	}
	seen := map[string]bool{}
	for _, file := range files {
		f, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 1<<20), 1<<26)
		line := 0
		for scanner.Scan() {
			line++
			text := strings.TrimSpace(scanner.Text())
			if text == "" {
				continue
			}
			original, err := sf.ParseJSON([]byte(text))
			if err != nil {
				t.Fatal(err)
			}
			obj := original.(*sf.Object)
			typ, _ := obj.At("type").(string)
			var target any
			if typ == "session" {
				target = new(HeaderLine)
			} else if e, ok := NewEvent(typ); ok {
				target = e
			} else {
				if obj.At("ignorable") != true && !strings.HasPrefix(typ, "plugin:") {
					t.Errorf("%s:%d unknown event type %s", file, line, typ)
				}
				continue
			}
			seen[typ] = true
			// Projected snapshots omit seq/time; the schema requires them.
			for _, key := range []string{"seq", "time"} {
				if typ != "session" && !obj.Has(key) {
					obj.Set(key, 0)
				}
			}
			// The snapshot normalizer replaces request/header tool schemas with
			// "{{tools}}" or their bare names (session-snapshot normalize.ts
			// scrubModelRequestContent); that projection is not schema data.
			if typ == "request/header" {
				if data, ok := sf.AsObject(obj.At("data")); ok {
					if header, ok := sf.AsObject(data.At("header")); ok && header.Has("tools") {
						header.Set("tools", sf.Arr())
					}
				}
			}
			raw, _ := sf.MarshalJS(obj)
			if err := json.Unmarshal(raw, target); err != nil {
				if strings.Contains(text, "{{") {
					continue // scrub token where the schema expects a structured value
				}
				t.Errorf("%s:%d %s: %v", file, line, typ, err)
				continue
			}
			again, err := json.Marshal(target)
			if err != nil {
				t.Fatal(err)
			}
			back, err := sf.ParseJSON(again)
			if err != nil {
				t.Fatal(err)
			}
			if !sf.DeepEqual(back, obj) {
				t.Errorf("%s:%d %s does not round-trip:\n got %s\nwant %s", file, line, typ, again, raw)
			}
		}
		f.Close()
	}
	// DSH has recordings of these only in v2/v3 form (snapshots/web/schedule-catalog,
	// snapshots/sdk/subagent-dsh-sdk-dynamic-route), never as session.v4.jsonl.
	noV4Recording := map[string]bool{
		"schedule/change":                 true,
		"subagent/model-selection-policy": true,
		"working-directory/change":        true,
	}
	for _, typ := range SchemaEventTypes {
		if !seen[typ] && !noV4Recording[typ] {
			t.Errorf("no snapshot event exercised %s", typ)
		}
	}
}
