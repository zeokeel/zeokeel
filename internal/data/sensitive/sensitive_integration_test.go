package sensitive

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/test/pgtest"
)

// TestPredicateOnPostgres 验证改写后的谓词与密文、盲索引列在 PG 19 上按规格工作。
func TestPredicateOnPostgres(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, pgtest.NewDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	if _, err := conn.Exec(ctx, `CREATE TABLE c (id int PRIMARY KEY, phone text, _bidx_t9q2w7e4r6 bytea)`); err != nil {
		t.Fatal(err)
	}
	c, _ := newCodec(t, "crm")
	for i, v := range []any{"111", "222", nil, "111"} {
		ct, bi, err := c.Seal(fieldID, v)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Exec(ctx, `INSERT INTO c VALUES ($1, $2, $3)`, i+1, ct, bi); err != nil {
			t.Fatal(err)
		}
	}
	count := func(op string, v any) []int {
		t.Helper()
		var args []any
		where, err := c.Predicate(fieldID, `"phone"`, `"_bidx_t9q2w7e4r6"`, op, v, func(a any) string {
			args = append(args, a)
			return "$" + string(rune('0'+len(args)))
		})
		if err != nil {
			t.Fatal(err)
		}
		rows, err := conn.Query(ctx, `SELECT id FROM c WHERE `+where+` ORDER BY id`, args...)
		if err != nil {
			t.Fatalf("%s: %v", where, err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[int])
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	check := func(op string, v any, want ...int) {
		t.Helper()
		got := count(op, v)
		if len(got) != len(want) {
			t.Fatalf("%s %v: 得到 %v，期望 %v", op, v, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s %v: 得到 %v，期望 %v", op, v, got, want)
			}
		}
	}
	check("eq", "111", 1, 4)
	check("ne", "111", 2, 3)
	check("in", []any{"222", "333"}, 2)
	check("nin", []any{"222"}, 1, 3, 4)
	check("is_null", true, 3)
	check("is_null", false, 1, 2, 4)

	var ct string
	if err := conn.QueryRow(ctx, `SELECT phone FROM c WHERE id = 2`).Scan(&ct); err != nil {
		t.Fatal(err)
	}
	if v, err := c.Open(ct); err != nil || v != "222" {
		t.Fatalf("从库中读出的密文解密 = %v, %v", v, err)
	}
}
