package sandbox

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

func TestAuthorizeBridgeCall(t *testing.T) {
	t.Parallel()
	task := BridgeTask{TaskID: "task-1", HostUID: 100001, Token: "tok-secret", AllowedCaps: map[string]bool{"crm.customer.create": true}}
	codeOf := func(err error) contract.Code {
		var ce *contract.Error
		if errors.As(err, &ce) {
			return ce.Code
		}
		return ""
	}
	if err := AuthorizeBridgeCall(100001, task, "tok-secret", "crm.customer.create", false); err != nil {
		t.Fatalf("合法调用被拒绝: %v", err)
	}
	cases := []struct {
		name    string
		uid     uint32
		token   string
		cap     string
		term    bool
		task    BridgeTask
		wantErr contract.Code
	}{
		{"peer uid 不匹配", 100002, "tok-secret", "crm.customer.create", false, task, contract.CodeForbidden},
		{"token 不匹配", 100001, "wrong", "crm.customer.create", false, task, contract.CodeForbidden},
		{"token 为空", 100001, "", "crm.customer.create", false, task, contract.CodeForbidden},
		{"任务已终态", 100001, "tok-secret", "crm.customer.create", true, task, contract.CodeConflict},
		{"能力不在 allowedCaps", 100001, "tok-secret", "billing.account.read", false, task, contract.CodeForbidden},
		{"能力为空", 100001, "tok-secret", "", false, task, contract.CodeInvalidInput},
		{"allowedCaps 为空", 100001, "tok-secret", "crm.customer.create", false, BridgeTask{TaskID: "t", HostUID: 100001, Token: "tok-secret"}, contract.CodeForbidden},
	}
	for _, tc := range cases {
		err := AuthorizeBridgeCall(tc.uid, tc.task, tc.token, tc.cap, tc.term)
		if err == nil {
			t.Errorf("%s: 应拒绝", tc.name)
			continue
		}
		if got := codeOf(err); got != tc.wantErr {
			t.Errorf("%s: 错误码 = %q，期望 %q（err=%v）", tc.name, got, tc.wantErr, err)
		}
	}
}

func TestWriteTokenFile(t *testing.T) {
	requireRoot(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "token")
	if err := WriteTokenFile(context.Background(), dir, "token", "tok-abc", 100001, 100002); err != nil {
		t.Fatalf("WriteTokenFile 失败: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "tok-abc" {
		t.Fatalf("token 文件内容异常: %q err=%v", b, err)
	}
	st := statFileT(t, path)
	if st.Uid != 100001 || st.Gid != 100002 {
		t.Errorf("token 属主 = %d:%d，期望 100001:100002", st.Uid, st.Gid)
	}
	if st.Mode&0o777 != 0o600 {
		t.Errorf("token 权限 = %o，期望 600", st.Mode&0o777)
	}
	for _, bad := range []string{"", "relative/dir", dir + "/../x"} {
		if err := WriteTokenFile(context.Background(), bad, "token", "x", 1, 1); err == nil {
			t.Errorf("非法目录 %q 应被拒绝", bad)
		}
	}
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`} {
		if err := WriteTokenFile(context.Background(), dir, bad, "x", 1, 1); err == nil {
			t.Errorf("非法文件名 %q 应被拒绝", bad)
		}
	}
	if err := WriteTokenFile(context.Background(), dir, "t2", "", 1, 1); err == nil {
		t.Error("空 token 应被拒绝")
	}
}

// bridgeTestClient 向 socket 发送一条 JSON 请求并读取响应。
func bridgeTestClient(t *testing.T, sock string, req bridgeRequest) bridgeResponse {
	t.Helper()
	conn, err := net.DialTimeout("unix", sock, 3*time.Second)
	if err != nil {
		t.Fatalf("连接桥 socket 失败: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	b, _ := json.Marshal(req)
	if _, err := conn.Write(append(b, '\n')); err != nil {
		t.Fatalf("写请求失败: %v", err)
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		t.Fatalf("读响应失败: %v", err)
	}
	var resp bridgeResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatalf("响应 JSON 非法: %q: %v", line, err)
	}
	return resp
}

func TestBridgeEndToEnd(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	var got []string
	bridge := NewBridge(BridgeOptions{
		SocketDir: dir,
		Handler: func(ctx context.Context, taskID, capability string, input json.RawMessage) (json.RawMessage, error) {
			mu.Lock()
			got = append(got, fmt.Sprintf("%s|%s|%s", taskID, capability, string(input)))
			mu.Unlock()
			switch capability {
			case "crm.customer.notfound":
				return nil, contract.Errorf(contract.CodeNotFound, "客户不存在")
			case "crm.customer.boom":
				return nil, errors.New("数据库连接失败（内部细节）")
			}
			return json.RawMessage(`{"id":"c-1"}`), nil
		},
	})
	defer bridge.Close()

	uid := uint32(os.Geteuid())
	task := BridgeTask{TaskID: "task-1", HostUID: uid, Token: "tok-secret", AllowedCaps: map[string]bool{
		"crm.customer.create": true, "crm.customer.notfound": true, "crm.customer.boom": true,
	}}
	sock, err := bridge.AddTask(context.Background(), task)
	if err != nil {
		t.Fatalf("AddTask 失败: %v", err)
	}
	if sock != filepath.Join(dir, "task-1.sock") {
		t.Fatalf("socket 路径 = %q", sock)
	}
	if st, err := os.Stat(sock); err != nil || st.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket 文件未创建或类型异常: %v", err)
	}
	if st := statFileT(t, sock); st.Mode&0o777 != 0o600 {
		t.Errorf("socket 权限 = %o，期望 600", st.Mode&0o777)
	}

	// 合法调用：SO_PEERCRED uid 与 host_uid 一致 + token + allowedCaps
	resp := bridgeTestClient(t, sock, bridgeRequest{Token: "tok-secret", Capability: "crm.customer.create", Input: json.RawMessage(`{"name":"张三"}`)})
	if !resp.OK || string(resp.Result) != `{"id":"c-1"}` {
		t.Fatalf("合法调用响应异常: %+v", resp)
	}
	mu.Lock()
	if len(got) != 1 || got[0] != `task-1|crm.customer.create|{"name":"张三"}` {
		t.Fatalf("handler 入参异常: %v", got)
	}
	mu.Unlock()

	// token 不匹配
	resp = bridgeTestClient(t, sock, bridgeRequest{Token: "wrong", Capability: "crm.customer.create"})
	if resp.OK || resp.Error == nil || resp.Error.Code != string(contract.CodeForbidden) {
		t.Fatalf("错误 token 应返回 forbidden: %+v", resp)
	}
	// 能力未被 allowedCaps 允许
	resp = bridgeTestClient(t, sock, bridgeRequest{Token: "tok-secret", Capability: "billing.account.read"})
	if resp.OK || resp.Error == nil || resp.Error.Code != string(contract.CodeForbidden) {
		t.Fatalf("越权能力应返回 forbidden: %+v", resp)
	}
	// handler 返回 contract.Error：透传错误码与消息
	resp = bridgeTestClient(t, sock, bridgeRequest{Token: "tok-secret", Capability: "crm.customer.notfound"})
	if resp.OK || resp.Error == nil || resp.Error.Code != string(contract.CodeNotFound) || !strings.Contains(resp.Error.Message, "客户不存在") {
		t.Fatalf("contract 错误透传异常: %+v", resp)
	}
	// handler 返回普通 error：不泄露内部细节，统一 internal
	resp = bridgeTestClient(t, sock, bridgeRequest{Token: "tok-secret", Capability: "crm.customer.boom"})
	if resp.OK || resp.Error == nil || resp.Error.Code != string(contract.CodeInternal) {
		t.Fatalf("内部错误映射异常: %+v", resp)
	}
	if strings.Contains(resp.Error.Message, "数据库") {
		t.Errorf("内部错误细节不应泄露: %+v", resp.Error)
	}

	// SO_PEERCRED uid 不匹配：任务声明的 host_uid 与真实对端 uid 不同
	task2 := BridgeTask{TaskID: "task-2", HostUID: uid + 1, Token: "tok-2", AllowedCaps: map[string]bool{"crm.customer.create": true}}
	sock2, err := bridge.AddTask(context.Background(), task2)
	if err != nil {
		t.Fatal(err)
	}
	resp = bridgeTestClient(t, sock2, bridgeRequest{Token: "tok-2", Capability: "crm.customer.create"})
	if resp.OK || resp.Error == nil || resp.Error.Code != string(contract.CodeForbidden) {
		t.Fatalf("SO_PEERCRED uid 不匹配应拒绝: %+v", resp)
	}

	// 非法 JSON
	conn, err := net.DialTimeout("unix", sock, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Write([]byte("not-json\n"))
	line, _ := bufio.NewReader(conn).ReadBytes('\n')
	_ = conn.Close()
	var badResp bridgeResponse
	if err := json.Unmarshal(line, &badResp); err != nil || badResp.OK || badResp.Error == nil || badResp.Error.Code != string(contract.CodeInvalidInput) {
		t.Fatalf("非法 JSON 应返回 invalid_input: %q", line)
	}

	// 任务终态：移除后 socket 被销毁，连接失败；重复移除幂等
	if err := bridge.RemoveTask(context.Background(), "task-1"); err != nil {
		t.Fatalf("RemoveTask 失败: %v", err)
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Errorf("终态后 socket 应被删除: %v", err)
	}
	if _, err := net.DialTimeout("unix", sock, 500*time.Millisecond); err == nil {
		t.Error("终态后不应还能连接桥")
	}
	if err := bridge.RemoveTask(context.Background(), "task-1"); err != nil {
		t.Errorf("重复 RemoveTask 应幂等: %v", err)
	}
	// 未知任务/非法 taskID
	if _, err := bridge.AddTask(context.Background(), BridgeTask{TaskID: "../evil", HostUID: uid, Token: "t"}); err == nil {
		t.Error("非法 taskID 应被拒绝")
	}
	if _, err := bridge.AddTask(context.Background(), BridgeTask{TaskID: "t-empty-token", HostUID: uid}); err == nil {
		t.Error("空 token 应被拒绝")
	}
}
