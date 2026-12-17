package workflow

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

// platform.notification.send（流程 notify 动作）写入站内信后经 PushToChannels 按渠道推送，同一键不重复。
func TestPushToChannels(t *testing.T) {
	te := newTestEnv(t)
	te.withOutbound(t)
	ep := newFakeEndpoint(t)
	ep.set(200, `{"errcode":0}`)
	te.deps.Channels = fakeChannels{
		{Name: "wx", Type: "wecom", URL: ep.srv.URL + "/send"},
		{Name: "only-approval", Type: "wecom", URL: ep.srv.URL + "/approval", Kinds: []string{NotifyApproval}},
	}
	te.rebuild(t)
	for range 2 {
		te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
			return te.e.PushToChannels(ctx, tx, Notification{App: te.app, Kind: NotifyAutomation, Title: "自动提醒"}, "send-1")
		})
	}
	te.runJobs(t, 5)
	if r := ep.requests(); len(r) != 1 || r[0].Path != "/send" {
		t.Fatalf("推送 = %+v", r)
	}
}
