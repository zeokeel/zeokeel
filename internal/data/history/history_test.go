package history

import (
	"encoding/json"
	"testing"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

func obj() *model.Object {
	return &model.Object{Name: "o", Fields: []*model.Field{
		{ID: "fld_a", Name: "a", Type: model.TypeText},
		{ID: "fld_b", Name: "b", Type: model.TypeMoney},
		{ID: "fld_s", Name: "s", Type: model.TypeText, Sensitive: true},
		{ID: "fld_m", Name: "m", Type: model.TypeMultienum},
	}}
}

func TestChanges(t *testing.T) {
	old := map[string]any{"a": "x", "b": "1.00", "s": "p", "m": []any{"a"}, "owner_id": "u1", "row_version": 1}
	cur := map[string]any{"a": "x", "b": "2.00", "s": "q", "m": []any{"a", "b"}, "owner_id": "u2", "row_version": 2}
	got := Changes(obj(), old, cur, true)
	b, _ := json.Marshal(got)
	want := `{"fld_b":["1.00","2.00"],"fld_m":[["a"],["a","b"]],"fld_s":["***","***"],"sys:owner_id":["u1","u2"]}`
	if string(b) != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
	got = Changes(obj(), old, cur, false)
	if got["fld_s"] != [2]any{"p", "q"} {
		t.Fatal(got["fld_s"])
	}
	// 新建：旧值为 null，只含有值的字段
	got = Changes(obj(), nil, map[string]any{"a": "x", "owner_id": "u1"}, true)
	b, _ = json.Marshal(got)
	if string(b) != `{"fld_a":[null,"x"],"sys:owner_id":[null,"u1"]}` {
		t.Fatal(string(b))
	}
}

func TestNames(t *testing.T) {
	ch := Changes(obj(), map[string]any{"a": "x"}, map[string]any{"a": "y", "s": "z"}, true)
	n := ByName(obj(), ch)
	b, _ := json.Marshal(n)
	if string(b) != `{"a":["x","y"],"s":["***","***"]}` {
		t.Fatal(string(b))
	}
}

// 加密字段（第 5.5.10 节）的历史一律掩码，不受 history.mask_sensitive 影响。
func TestChangesMaskEncryptedAlways(t *testing.T) {
	o := &model.Object{Name: "o", Fields: []*model.Field{
		{ID: "fld_e", Name: "e", Type: model.TypePhone, Sensitive: true, Encrypted: true},
	}}
	for _, mask := range []bool{true, false} {
		got := Changes(o, map[string]any{"e": "1"}, map[string]any{"e": "2"}, mask)
		if got["fld_e"] != [2]any{Masked, Masked} {
			t.Fatalf("mask=%v: %v", mask, got["fld_e"])
		}
		got = Changes(o, nil, map[string]any{"e": "2"}, mask)
		if got["fld_e"] != [2]any{nil, Masked} {
			t.Fatalf("新建 mask=%v: %v", mask, got["fld_e"])
		}
	}
}
