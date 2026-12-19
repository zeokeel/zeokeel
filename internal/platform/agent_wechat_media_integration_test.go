package platform

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound/ilink"
)

// 微信收到的图片与文件写入工作区 uploads/（第 21.12.5 节，ADR-477）。

// fakeWechatMedia 在 fakeWechat 之上实现媒体下载（按 encrypt_query_param 返回明文；"bad" 返回错误）。
type fakeWechatMedia struct {
	*fakeWechat
	media     map[string][]byte
	downloads int
}

func (f *fakeWechatMedia) DownloadMedia(_ context.Context, _ string, ref ilink.MediaRef, maxBytes int64) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.downloads++
	b, ok := f.media[ref.Query]
	if !ok {
		return nil, errors.New("CDN 返回 403")
	}
	if int64(len(b)) > maxBytes {
		return nil, errors.New("超过上限")
	}
	return b, nil
}

func mediaMsg(t *testing.T, id, from, text string, items ...string) ilink.Message {
	t.Helper()
	list := []string{}
	if text != "" {
		list = append(list, `{"type":1,"text_item":{"text":`+string(mustMarshal(text))+`}}`)
	}
	list = append(list, items...)
	var m ilink.Message
	if err := json.Unmarshal([]byte(`{"message_id":"`+id+`","from_user_id":"`+from+`","message_type":1,"context_token":"ctx-m","item_list":[`+
		strings.Join(list, ",")+`]}`), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

const (
	wxImageItem = `{"type":2,"image_item":{"media":{"encrypt_query_param":"img","aes_key":"a2V5a2V5a2V5a2V5a2V5aw=="}}}`
	wxFileItem  = `{"type":4,"file_item":{"media":{"encrypt_query_param":"pdf","aes_key":"a2V5a2V5a2V5a2V5a2V5aw=="},"file_name":"合同.pdf"}}`
	wxBadItem   = `{"type":2,"image_item":{"media":{"encrypt_query_param":"bad","aes_key":"a2V5a2V5a2V5a2V5a2V5aw=="}}}`
)

var wxPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x02\x00\x00\x00\x03\x08\x02\x00\x00\x00")

func TestWechatInboundMediaToWorkspace(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	base := &fakeWechat{}
	e := wechatTestEnv(t, base, &now)
	api := &fakeWechatMedia{fakeWechat: base, media: map[string][]byte{"img": wxPNG, "pdf": []byte("%PDF-1.7 合同")}}
	e.svc.d.Wechat = api
	usersDir := e.useTempWorkspaces(t)
	ctx := context.Background()
	user := e.seedUser(t, uniq("wx_media_ws"))
	id := bindWechat(t, e, base, user)
	owner := ownerOf(user)
	ws := userWorkspace(usersDir, user)

	// 文字 + 图片 + 文件：保存到 uploads/，任务带附件
	m := mediaMsg(t, "mm1", owner, "帮我看看这份合同", wxImageItem, wxFileItem)
	base.updates = []ilink.Updates{{Msgs: []ilink.Message{m, m}, Buf: "c1"}} // 重复消息只处理一次
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	img := "uploads/微信图片-20261215-090000.png"
	for rel, want := range map[string]string{img: string(wxPNG), "uploads/合同.pdf": "%PDF-1.7 合同"} {
		b, err := os.ReadFile(filepath.Join(ws, filepath.FromSlash(rel)))
		if err != nil || string(b) != want {
			t.Fatalf("%s = %q %v", rel, b, err)
		}
	}
	if ents, _ := os.ReadDir(filepath.Join(ws, "uploads")); len(ents) != 2 {
		t.Fatalf("uploads 文件数 = %d，want 2（重复消息不得重复保存）", len(ents))
	}
	var goal string
	var used []byte
	personalChatScan(t, e, `SELECT goal, used FROM platform.agent_task WHERE user_id = $1`, []any{user}, &goal, &used)
	if goal != "帮我看看这份合同" {
		t.Fatalf("goal = %q", goal)
	}
	var u struct {
		Attachments []agentAttachment `json:"attachments"`
	}
	_ = json.Unmarshal(used, &u)
	if len(u.Attachments) != 2 || u.Attachments[0].Path != img || u.Attachments[0].Kind != "image" ||
		u.Attachments[1].Path != "uploads/合同.pdf" || u.Attachments[1].Kind != "file" {
		t.Fatalf("附件 = %+v", u.Attachments)
	}
	var content []byte
	personalChatScan(t, e, `SELECT m.content FROM platform.assistant_message m JOIN platform.agent_task t ON t.conversation_id = m.conversation_id
WHERE t.user_id = $1 AND m.role = 'user'`, []any{user}, &content)
	if !strings.Contains(string(content), `"attachments"`) || !strings.Contains(string(content), "合同.pdf") {
		t.Fatalf("会话消息 = %s", content)
	}

	// 只有图片：任务目标为 "请查看附件：…"
	base.updates = []ilink.Updates{{Msgs: []ilink.Message{mediaMsg(t, "mm2", owner, "", wxImageItem)}, Buf: "c2"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1 AND goal = '请查看附件：微信图片-20261215-090000 (1).png'`, user); n != 1 {
		t.Fatalf("只有图片的任务数 = %d", n)
	}

	// 下载失败且没有文字：回复说明，不建任务
	base.updates = []ilink.Updates{{Msgs: []ilink.Message{mediaMsg(t, "mm3", owner, "", wxBadItem)}, Buf: "c3"}}
	if err := e.svc.WechatPollOnce(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.WechatDeliver(ctx, 10); err != nil {
		t.Fatal(err)
	}
	got := base.texts()
	if len(got) == 0 || !strings.Contains(got[len(got)-1], "没有收到") || !strings.Contains(got[len(got)-1], "https://paas.example.com/assistant") {
		t.Fatalf("下载失败回复 = %v", got)
	}
	if n := e.count(t, `SELECT count(*) FROM platform.agent_task WHERE user_id = $1`, user); n != 2 {
		t.Fatalf("任务数 = %d，want 2", n)
	}
	// 审计只记数量
	var args []byte
	personalChatScan(t, e, `SELECT args FROM platform.audit WHERE capability_id = 'platform.assistant.wechat.message' AND user_id = $1 ORDER BY at, id LIMIT 1`, []any{user}, &args)
	if !strings.Contains(string(args), `"files": 2`) || strings.Contains(string(args), "合同") {
		t.Fatalf("审计参数 = %s", args)
	}
}
