package platform

import (
	"testing"

	"github.com/google/uuid"
)

// seedBatchConfirmExamples 为 platform.confirmation.retry_failed 的示例准备一条已结束、有一项失败的批量确认（ADR-387）。
func (e *testEnv) seedBatchConfirmExamples(t *testing.T) {
	t.Helper()
	a := batchArgs{Executor: "example_send", Title: "通过飞书发送 2 条消息", Action: "发送", Items: []BatchItem{
		{Target: "张三", Content: "周五的评审会改到周六。", Payload: []byte(`{}`)},
		{Target: "李四", Content: "周五的评审会改到周六。", Payload: []byte(`{}`)},
	}}
	hash, body, err := batchHash(a)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, `DELETE FROM platform.pending_confirmation WHERE id = $1`, uuid.MustParse(exConfRetry))
	e.exec(t, `INSERT INTO platform.pending_confirmation (id, user_id, client_id, scopes, channel, capability_id, args, args_hash, preview, risk, status,
 requires_reauth, created_at, expires_at, decided_at, env, kind, decided_via, item_results, result)
VALUES ($1, $2, $3, '{}', 'agent', 'platform.batch.example_send', $4, $5, '"通过飞书发送 2 条消息"', 'medium', 'executed', false, now(), now() + interval '8 hours',
 now(), 'prod', 'batch', 'ui', '[{"index":0,"status":"done"},{"index":1,"status":"failed","error":"对方不在通讯录里"}]', '{"total":2,"succeeded":1,"failed":1}')`,
		uuid.MustParse(exConfRetry), uuid.MustParse(exAdminUser), "agent:"+uuid.Nil.String(), body, hash)
}
