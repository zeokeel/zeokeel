// Port of DSH packages/session/session-format/tests/json.spec.ts.

package sessionformat

import (
	"math"
	"testing"
)

func TestLosslessSessionFormatJSONSnapshots(t *testing.T) {
	t.Run("refuses values that JSON cannot preserve", func(t *testing.T) {
		for name, value := range map[string]Value{
			"negative zero":     math.Copysign(0, -1),
			"non-finite number": math.Inf(1),
			"undefined member":  &Object{keys: []string{"value"}, vals: map[string]Value{"value": Undefined}},
			"unsupported type":  struct{}{},
		} {
			if _, err := SnapshotSessionFormatJson(value, "payload"); err == nil || err.Error() != "payload is not lossless JSON" {
				t.Errorf("%s: %v", name, err)
			}
		}
	})

	t.Run("detaches and retains repeated values and __proto__ keys", func(t *testing.T) {
		shared := NewObject("value", 1)
		source := jo(t, `{"__proto__":{"safe":true}}`)
		source.Set("values", Arr(shared, shared))
		snapshot, err := SnapshotSessionFormatJson(source, "")
		if err != nil {
			t.Fatal(err)
		}
		expectEqual(t, snapshot, source)
		if snapshot.(*Object) == source {
			t.Fatal("not detached")
		}
		if Stringify(snapshot) != `{"__proto__":{"safe":true},"values":[{"value":1},{"value":1}]}` {
			t.Fatal(Stringify(snapshot))
		}
	})

	t.Run("refuses invalid scalar coordinates", func(t *testing.T) {
		_, err := SessionFormatCount(-1.0, "count")
		expectErr(t, err, "non-negative")
		_, err = SessionFormatSafeInteger(1.5, "integer")
		expectErr(t, err, "safe integer")
		_, err = InspectSessionFormatVersion([]Value{})
		expectErr(t, err, "header")
	})

	t.Run("refuses a non-object header snapshot", func(t *testing.T) {
		_, err := SnapshotSessionFormatHeader(nil, "")
		expectErr(t, err, "header|object")
		_, err = SnapshotSessionFormatHeader(jo(t, `{"version":1,"id":"missing-seeded","createdAt":1,"delegationDepth":0}`), "")
		expectErr(t, err, "isSeeded")
	})
}
