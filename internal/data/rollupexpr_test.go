package data

import (
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

func TestRollupExpr(t *testing.T) {
	app := testModel("crm")
	s := New(Deps{})
	deal := app.Object("deal")
	sql, args, err := s.rollupExpr(app, deal.Field("lines_count"), 2)
	if err != nil || len(args) != 0 || !strings.Contains(sql, "coalesce((SELECT count(*) FROM") || !strings.Contains(sql, "::bigint") {
		t.Fatalf("%s %v %v", sql, args, err)
	}
	f := *deal.Field("lines_total")
	r := *f.Rollup
	r.Filter = `child.label == "a"`
	f.Rollup = &r
	sql, args, err = s.rollupExpr(app, &f, 3)
	if err != nil || len(args) != 1 || !strings.Contains(sql, "$3") || !strings.Contains(sql, "round((coalesce((SELECT sum(c.") {
		t.Fatalf("%s %v %v", sql, args, err)
	}
	for _, mut := range []func(r *model.Rollup){
		func(r *model.Rollup) { r.Child = "nope" },
		func(r *model.Rollup) { r.Aggregate = "median" },
		func(r *model.Rollup) { r.Filter = "child.nope == 1" },
		func(r *model.Rollup) { r.Filter = "user.id == child.label" },
	} {
		r := *deal.Field("lines_total").Rollup
		mut(&r)
		g := *deal.Field("lines_total")
		g.Rollup = &r
		if _, _, err := s.rollupExpr(app, &g, 2); err == nil {
			t.Fatalf("应报错: %+v", r)
		}
	}
}
