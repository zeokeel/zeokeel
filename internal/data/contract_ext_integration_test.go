package data

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 新增能力（流转、历史、共享、批量、导入导出、评论）的契约测试：每个示例符合 inputSchema、能执行、输出符合 outputSchema。
func TestExtendedContractExamples(t *testing.T) {
	e := newTestEnv(t)
	e.svc.d.Files = &memFiles{}
	exID := uuid.MustParse(ExampleRecordID)
	reset := func() {
		e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM app_`+e.key+`_sys.comment`)
			if err == nil {
				_, err = tx.Exec(ctx, `DELETE FROM app_`+e.key+`.deal WHERE id = $1`, exID)
			}
			if err == nil {
				_, err = tx.Exec(ctx, `DELETE FROM app_`+e.key+`.customer WHERE id = $1`, exID)
			}
			return err
		})
		e.seed(t, "deal", adminUser, rec{"id": exID, "name": "示例", "stage": "lead", "amount": "10.00"})
		e.seed(t, "customer", adminUser, rec{"id": exID, "name": "示例客户"}) // 评论示例使用第一个对象
		e.migrator(t, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO app_`+e.key+`_sys.comment (id, object_id, record_id, author_id, body, created_at) VALUES ($1, $2, $3, $4, 'x', now())`,
				uuid.MustParse(ExampleCommentID), e.app.Object("deal").ID, exID, adminUser)
			return err
		})
	}
	for _, v := range []string{"history", "share", "unshare", "shares", "bulk_update", "bulk_transition", "bulk_delete", "import", "export", "lose"} {
		reset()
		checkExamples(context.Background(), t, e.specOf(t, "deal", v), principal(adminUser))
	}
	specs, err := e.svc.AppCapabilities(e.app)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range specs {
		switch s.ID {
		case e.key + ".comment.list", e.key + ".comment.create", e.key + ".comment.delete":
			reset()
			checkExamples(context.Background(), t, s, principal(adminUser))
		}
	}
}
