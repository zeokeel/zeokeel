package query

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func cursorFor(t *testing.T, sort []SortItem, vals []string, id string) string {
	t.Helper()
	env := testEnv()
	c, err := newCompiler(context.Background(), env, env.App.Object("opportunity"), "t")
	if err != nil {
		t.Fatal(err)
	}
	keys, err := c.sortKeys(sort)
	if err != nil {
		t.Fatal(err)
	}
	cur := &cursor{Sort: sortDigest(keys), ID: id}
	for _, v := range vals {
		cur.Values = append(cur.Values, json.RawMessage(v))
	}
	tok, err := encodeCursor(fakeSigner{}, cur)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func keysetSQL(t *testing.T, vals []string) (string, []any) {
	t.Helper()
	sort := []SortItem{{Field: "close_date", Dir: "asc"}, {Field: "total", Dir: "desc"}}
	tok := cursorFor(t, sort, vals, "01900000-0000-7000-8000-000000000009")
	env := testEnv()
	p, err := CompileQuery(context.Background(), env, env.App.Object("opportunity"),
		&Request{Fields: []string{"name"}, Sort: sort, Cursor: &tok})
	if err != nil {
		t.Fatal(err)
	}
	// 游标条件在行级谓词之后：截取 ORDER BY 之前的最后一个 AND 片段
	i := strings.Index(p.SQL, shareSQL("t", 3)+")")
	j := strings.Index(p.SQL, " ORDER BY ")
	return strings.TrimPrefix(p.SQL[i+len(shareSQL("t", 3))+1:j], " AND "), p.Args[6:]
}

func TestKeysetTemplates(t *testing.T) {
	cases := []struct {
		vals []string
		sql  string
		args []any
	}{
		{[]string{`"2026-12-01"`, `100.50`},
			`((t."close_date" > $7::date OR t."close_date" IS NULL) OR (t."close_date" = $7::date AND (t."total" < $8::numeric OR t."total" IS NULL)) OR (t."close_date" = $7::date AND t."total" = $8::numeric AND t."id" < $9::uuid))`,
			[]any{"2026-12-01", "100.50", "01900000-0000-7000-8000-000000000009"}},
		{[]string{`null`, `100.50`},
			`((t."close_date" IS NULL AND (t."total" < $7::numeric OR t."total" IS NULL)) OR (t."close_date" IS NULL AND t."total" = $7::numeric AND t."id" < $8::uuid))`,
			[]any{"100.50", "01900000-0000-7000-8000-000000000009"}},
		{[]string{`null`, `null`},
			`(t."close_date" IS NULL AND t."total" IS NULL AND t."id" < $7::uuid)`,
			[]any{"01900000-0000-7000-8000-000000000009"}},
	}
	for _, tc := range cases {
		sql, args := keysetSQL(t, tc.vals)
		if norm(sql) != norm(tc.sql) {
			t.Errorf("vals %v\n got  %s\n want %s", tc.vals, sql, tc.sql)
		}
		if len(args) != len(tc.args) {
			t.Errorf("args %v", args)
			continue
		}
		for i := range args {
			if args[i] != tc.args[i] {
				t.Errorf("args %v want %v", args, tc.args)
			}
		}
	}
}

func TestKeysetNotNullColumnAndNoSort(t *testing.T) {
	sort := []SortItem{{Field: "updated_at", Dir: "desc"}}
	tok := cursorFor(t, sort, []string{`"2026-12-01T00:00:00+08:00"`}, "01900000-0000-7000-8000-000000000009")
	env := testEnv()
	p, err := CompileQuery(context.Background(), env, env.App.Object("opportunity"), &Request{Fields: []string{"name"}, Sort: sort, Cursor: &tok})
	if err != nil {
		t.Fatal(err)
	}
	// 全部排序列 NOT NULL 且方向一致：行值比较，可直接作为 (updated_at DESC, id DESC) 索引的扫描条件（ADR-535）
	want := `(t."updated_at", t."id") < ($7::timestamptz, $8::uuid) ORDER BY t."updated_at" DESC, t."id" DESC`
	if !strings.Contains(p.SQL, want) {
		t.Fatal(p.SQL)
	}
	sort2 := []SortItem{{Field: "updated_at", Dir: "asc"}, {Field: "created_at", Dir: "asc"}}
	tok2 := cursorFor(t, sort2, []string{`"2026-12-01T00:00:00+08:00"`, `"2026-11-01T00:00:00+08:00"`}, "01900000-0000-7000-8000-000000000009")
	p, err = CompileQuery(context.Background(), env, env.App.Object("opportunity"), &Request{Fields: []string{"name"}, Sort: sort2, Cursor: &tok2})
	if err != nil {
		t.Fatal(err)
	}
	want = `(t."updated_at", t."created_at", t."id") > ($7::timestamptz, $8::timestamptz, $9::uuid) ORDER BY`
	if !strings.Contains(p.SQL, want) {
		t.Fatal(p.SQL)
	}
	// 方向不一致：不能用行值比较，回到逐位置分支
	sort3 := []SortItem{{Field: "updated_at", Dir: "asc"}, {Field: "created_at", Dir: "desc"}}
	tok3 := cursorFor(t, sort3, []string{`"2026-12-01T00:00:00+08:00"`, `"2026-11-01T00:00:00+08:00"`}, "01900000-0000-7000-8000-000000000009")
	p, err = CompileQuery(context.Background(), env, env.App.Object("opportunity"), &Request{Fields: []string{"name"}, Sort: sort3, Cursor: &tok3})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.SQL, `(t."updated_at" > $7::timestamptz OR (t."updated_at" = $7::timestamptz AND t."created_at" < $8::timestamptz) OR`) {
		t.Fatal(p.SQL)
	}
	tok = cursorFor(t, nil, nil, "01900000-0000-7000-8000-000000000009")
	p, err = CompileQuery(context.Background(), env, env.App.Object("opportunity"), &Request{Fields: []string{"name"}, Cursor: &tok})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.SQL, `AND t."id" > $7::uuid ORDER BY t."id" ASC`) {
		t.Fatal(p.SQL)
	}
}

func TestCursorTamperAndSortMismatch(t *testing.T) {
	sort := []SortItem{{Field: "close_date"}}
	tok := cursorFor(t, sort, []string{`"2026-12-01"`}, "01900000-0000-7000-8000-000000000009")
	env := testEnv()
	o := env.App.Object("opportunity")
	other := []SortItem{{Field: "close_date", Dir: "desc"}}
	_, err := CompileQuery(context.Background(), env, o, &Request{Sort: other, Cursor: &tok})
	assertCode(t, err, contract.CodeInvalidInput)
	bad := "x" + tok
	_, err = CompileQuery(context.Background(), env, o, &Request{Sort: sort, Cursor: &bad})
	assertCode(t, err, contract.CodeInvalidInput)
	_, err = CompileQuery(context.Background(), env, o, &Request{Sort: sort, Cursor: &tok})
	if err != nil {
		t.Fatal(err)
	}
}
