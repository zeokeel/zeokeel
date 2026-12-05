// Port of DSH packages/util/chunked-list/tests/chunked-list.spec.ts.

package chunkedlist

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func seq(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

func TestIteratesAnEmptyListAndRetainsZeroValues(t *testing.T) {
	if got := slices.Collect(IterateChunkedList[*int](nil)); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	head := AppendChunkedList[*int](nil, nil)
	if got := slices.Collect(IterateChunkedList(head)); len(got) != 1 || got[0] != nil {
		t.Fatalf("got %v", got)
	}
}

func TestKeepsEveryPrefixUnchangedAcrossChunkRolloversAndDivergentAppends(t *testing.T) {
	var head *ChunkedList[int]
	var prefixes []*ChunkedList[int]
	for value := range 200 {
		head = AppendChunkedList(head, value)
		prefixes = append(prefixes, head)
	}
	for index, prefix := range prefixes {
		if got := slices.Collect(IterateChunkedList(prefix)); !slices.Equal(got, seq(index+1)) {
			t.Fatalf("prefix %d = %v", index, got)
		}
	}
	if prefixes[64].Previous != prefixes[63] || prefixes[65].Previous != prefixes[63] {
		t.Fatal("older chunks are not shared")
	}
	if got := slices.Collect(IterateChunkedList(AppendChunkedList(prefixes[64], -1))); !slices.Equal(got, append(seq(65), -1)) {
		t.Fatalf("divergent append = %v", got)
	}
	if got := slices.Collect(IterateChunkedList(prefixes[65])); !slices.Equal(got, seq(66)) {
		t.Fatalf("prefix 65 changed: %v", got)
	}
}

func TestRetainsStoredObjectsByReference(t *testing.T) {
	value := &struct{ id string }{"first"}
	if got := slices.Collect(IterateChunkedList(AppendChunkedList(nil, value))); got[0] != value {
		t.Fatal("value copied")
	}
}

func TestRestoresJSONCheckpointsAndAppendsAtAndAfterRollover(t *testing.T) {
	var head *ChunkedList[float64]
	for value := range 130 {
		head = AppendChunkedList(head, float64(value))
		data, err := json.Marshal(head)
		if err != nil {
			t.Fatal(err)
		}
		head, err = ParseChunkedList(data, StrictJSON[float64])
		if err != nil {
			t.Fatal(err)
		}
	}
	got := slices.Collect(IterateChunkedList(head))
	if len(got) != 130 || got[129] != 129 {
		t.Fatalf("got %v", got)
	}
}

func TestCheckpointJSONShape(t *testing.T) {
	data, _ := json.Marshal(AppendChunkedList(nil, 1))
	if string(data) != `{"values":[1]}` {
		t.Fatalf("got %s", data)
	}
}

func TestRejectsAnInvalidCheckpoint(t *testing.T) {
	zeros := "[" + strings.TrimSuffix(strings.Repeat("0,", 65), ",") + "]"
	for _, checkpoint := range []string{
		`{"values":[]}`,
		`{"values":` + zeros + `}`,
		`{"values":["invalid"]}`,
		`{"values":[0],"extra":true}`,
		`{"values":[0],"previous":{"values":[]}}`,
		`{"values":[0],"previous":{"values":` + zeros + `}}`,
		`{"values":[0],"previous":{"values":["invalid"]}}`,
		`{"values":[0],"previous":{"values":[1],"extra":true}}`,
		`{}`,
	} {
		if _, err := ParseChunkedList([]byte(checkpoint), StrictJSON[float64]); err == nil {
			t.Errorf("accepted %s", checkpoint)
		}
	}
}
