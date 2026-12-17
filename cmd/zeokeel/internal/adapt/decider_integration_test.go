package adapt

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// 条目的行谓词（重新编号后）可以单独在 PG 中执行，结果符合数据范围。
func TestDeciderEntriesExecute(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	d := newDecider(t)
	row := func(owner, stage, reviewer string) string {
		return fmt.Sprintf(`(SELECT '%s'::uuid AS owner_id, ARRAY[]::uuid[] AS watchers, '%s'::text AS stage, '%s'::uuid AS reviewer) t`,
			owner, stage, reviewer)
	}
	other := userNone.String()
	cases := []struct {
		name string
		from string
		want []bool // 每个条目
	}{
		{"本人", row(userBoth.String(), "lead", other), []bool{true, false}},
		{"filter", row(other, "won", userBoth.String()), []bool{true, false}},
		{"无关", row(other, "lead", other), []bool{false, false}},
	}
	es := entries(t, d, userBoth, "opportunity", "read")
	for _, c := range cases {
		for i, e := range es {
			var got bool
			err := store.InTx(context.Background(), env.Runtime, store.TxOptions{Role: store.RolePlatformRW, ReadOnly: true},
				func(ctx context.Context, tx pgx.Tx) error {
					return tx.QueryRow(ctx, "SELECT "+e.Rows.SQL+" FROM "+c.from, e.Rows.Args...).Scan(&got)
				})
			if err != nil {
				t.Fatalf("%s 条目 %d: %v\n%s", c.name, i, err, e.Rows.SQL)
			}
			if got != c.want[i] {
				t.Errorf("%s 条目 %d = %v", c.name, i, got)
			}
		}
	}
}
