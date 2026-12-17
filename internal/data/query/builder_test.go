package query

import (
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/internal/expr/sqlgen"
)

func TestBuilderParamAndRebase(t *testing.T) {
	b := &builder{}
	if p := b.param("a"); p != "$1" {
		t.Fatal(p)
	}
	got := b.frag(sqlgen.Fragment{SQL: `t."owner_id" = $1 AND t."x" = ANY($2) AND 'a$1' = "b$2" AND t.y = $10`,
		Args: []any{"u", "v", 3, 4, 5, 6, 7, 8, 9, 10}})
	want := `t."owner_id" = $2 AND t."x" = ANY($3) AND 'a$1' = "b$2" AND t.y = $11`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if len(b.args) != 11 || b.args[0] != "a" || b.args[1] != "u" || b.args[10] != 10 {
		t.Fatalf("args %v", b.args)
	}
}

func TestBuilderFragEmptyIsTrue(t *testing.T) {
	b := &builder{}
	if got := b.frag(sqlgen.Fragment{}); got != "true" {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(b.args, []any(nil)) {
		t.Fatal(b.args)
	}
}

func TestBuilderFragEscapedQuote(t *testing.T) {
	b := &builder{args: []any{1}}
	got := b.frag(sqlgen.Fragment{SQL: `x = 'it''s $1' AND y = $1`, Args: []any{2}})
	if got != `x = 'it''s $1' AND y = $2` {
		t.Fatal(got)
	}
}
