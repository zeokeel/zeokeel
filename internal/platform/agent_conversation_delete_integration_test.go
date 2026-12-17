package platform

import (
	"context"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 删除个人助理会话前检查非终态任务（第 20.3.2 节）：有进行中/暂停的任务时拒绝并列出任务，取消后可删除。
func TestDeletePersonalConversationChecksTasks(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("conv_del"))
	conv := e.seedAgentConversation(t, user)
	task := e.createAgentTask(t, user, conv)

	_, err := e.svc.DeletePersonalConversation(ctx, user, conv)
	ce := contract.AsError(err)
	if ce == nil || ce.Code != contract.CodeConflict {
		t.Fatalf("有未结束任务时应 conflict：%v", err)
	}
	ids, _ := ce.Details["activeTaskIds"].([]string)
	if len(ids) != 1 || ids[0] != task.ID.String() {
		t.Fatalf("应列出未结束的任务：%v", ce.Details)
	}
	other := e.seedUser(t, uniq("conv_del_o"))
	if _, err := e.svc.DeletePersonalConversation(ctx, other, conv); contract.AsError(err) == nil || contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("他人会话应 not_found：%v", err)
	}
	if _, err := e.svc.CancelTask(ctx, task.ID, &user); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	n, err := e.svc.DeletePersonalConversation(ctx, user, conv)
	if err != nil || n != 1 {
		t.Fatalf("任务结束后应可删除：%d %v", n, err)
	}
	if e.count(t, `SELECT count(*) FROM platform.assistant_conversation WHERE id = $1`, conv) != 0 {
		t.Fatal("会话应已删除")
	}
}
