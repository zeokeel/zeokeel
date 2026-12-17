package query

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
)

func TestExportedBuilder(t *testing.T) {
	env := testEnv()
	o := env.App.Object("opportunity")
	b := NewBuilder(env.App, env.User)
	if p := b.Param("x"); p != "$1" {
		t.Fatal(p)
	}
	rows := b.Rows(o, "t", []model.Entry{{Rows: sqlgen.Fragment{SQL: `t."owner_id" = $1`, Args: []any{testUser}}}})
	if rows != `((t."owner_id" = $2) OR `+shareSQL("t", 3)+`)` {
		t.Fatal(rows)
	}
	if got := b.Rows(o, "t", nil); got != "false" {
		t.Fatal(got)
	}
	e := b.EditShare(o, "t")
	if !strings.Contains(e, `s.level = 'edit'`) || !strings.Contains(e, `s.record_id = t."id"`) {
		t.Fatal(e)
	}
	if one := b.Frag(sqlgen.Fragment{SQL: "t.a = $1", Args: []any{1}}); !strings.HasPrefix(one, "t.a = $") {
		t.Fatal(one)
	}
	if len(b.Args()) != 11 {
		t.Fatalf("%d", len(b.Args()))
	}
}

func TestRecordJSON(t *testing.T) {
	o := testEnv().App.Object("opportunity")
	got, err := RecordJSON(o, []byte(`{"id":"a","total":12.50,"score":3,"stage":null,"_calc_rev":2,"row_version":1,"close_date":"2026-12-01"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got["total"] != "12.50" || got["score"] != int64(3) || got["row_version"] != int64(1) || got["close_date"] != "2026-12-01" {
		t.Fatalf("%#v", got)
	}
	if _, ok := got["stage"]; ok {
		t.Fatal("NULL 字段应省略")
	}
	if _, ok := got["_calc_rev"]; ok {
		t.Fatal("内部列应省略")
	}
}
