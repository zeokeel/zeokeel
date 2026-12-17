package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/run"
)

// fakeBridge 启动一个只服务一次的 unix socket 假桥：读取请求 JSON，按 respond 返回响应行。
func fakeBridge(t *testing.T, sock string, reqCh chan<- map[string]any, respond func(map[string]any) string) {
	t.Helper()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("监听假桥失败: %v", err)
	}
	_ = ln.(*net.UnixListener).SetDeadline(time.Now().Add(10 * time.Second))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = ln.Close() })
	run.Go(ctx, "fake-bridge", func(ctx context.Context) error {
		defer ln.Close()
		conn, err := ln.Accept()
		if err != nil {
			return nil
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		var req map[string]any
		if err := json.NewDecoder(conn).Decode(&req); err != nil {
			_, _ = conn.Write([]byte(`{"ok":false,"error":{"code":"invalid_input","message":"bad request"}}` + "\n"))
			return nil
		}
		if reqCh != nil {
			reqCh <- req
		}
		_, _ = conn.Write([]byte(respond(req) + "\n"))
		return nil
	}, nil)
}

func writeToken(t *testing.T, dir, content string) string {
	t.Helper()
	p := filepath.Join(dir, "token")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func runClient(t *testing.T, env map[string]string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	getenv := func(k string) string { return env[k] }
	done := make(chan int, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run.Go(ctx, "zeokeel-call-client", func(ctx context.Context) error {
		done <- runCall(args, getenv, &out, &errb)
		return nil
	}, nil)
	select {
	case code = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("zeokeel-call 客户端超时")
	}
	return code, out.String(), errb.String()
}

func TestRunSuccessAndProtocol(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "bridge.sock")
	token := writeToken(t, dir, "tok-abc\n")
	reqCh := make(chan map[string]any, 1)
	fakeBridge(t, sock, reqCh, func(req map[string]any) string {
		return `{"ok":true,"result":{"id":"c-1","name":"张三"}}`
	})
	code, stdout, stderr := runClient(t, map[string]string{"ZEOKEEL_BRIDGE_DIR": dir}, "crm.customer.create", `{"name":"张三"}`)
	if code != 0 {
		t.Fatalf("退出码 = %d，stderr=%q", code, stderr)
	}
	if strings.TrimSpace(stdout) != `{"id":"c-1","name":"张三"}` {
		t.Fatalf("stdout = %q", stdout)
	}
	if stderr != "" {
		t.Fatalf("成功时 stderr 应为空: %q", stderr)
	}
	req := <-reqCh
	if req["token"] != "tok-abc" {
		t.Errorf("请求 token = %v（应去除文件尾换行）", req["token"])
	}
	if req["capability"] != "crm.customer.create" {
		t.Errorf("请求 capability = %v", req["capability"])
	}
	in, _ := req["input"].(map[string]any)
	if in["name"] != "张三" {
		t.Errorf("请求 input = %v", req["input"])
	}
	if strings.Contains(stdout, token) || strings.Contains(stderr, token) {
		t.Error("客户端输出不得包含 token")
	}
}

func TestRunDefaultInputAndExplicitPaths(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "custom.sock")
	tokFile := writeToken(t, dir, "tok-custom")
	reqCh := make(chan map[string]any, 1)
	fakeBridge(t, sock, reqCh, func(map[string]any) string { return `{"ok":true,"result":null}` })
	// 显式 --socket/--token-file；省略参数 → 默认 {}。
	code, stdout, stderr := runClient(t, nil, "--socket", sock, "--token-file", tokFile, "platform.user.me")
	if code != 0 {
		t.Fatalf("退出码 = %d，stderr=%q", code, stderr)
	}
	if strings.TrimSpace(stdout) != "null" {
		t.Fatalf("stdout = %q", stdout)
	}
	req := <-reqCh
	if req["token"] != "tok-custom" {
		t.Errorf("token = %v", req["token"])
	}
	in, ok := req["input"].(map[string]any)
	if !ok || len(in) != 0 {
		t.Errorf("默认 input 应为空对象: %v", req["input"])
	}
}

func TestRunDiscoversTaskSocket(t *testing.T) {
	// 只有 /run/zeokeel/<task_id>.sock、没有 bridge.sock 时，自动发现唯一 socket。
	dir := t.TempDir()
	sock := filepath.Join(dir, "task-123.sock")
	writeToken(t, dir, "tok-1")
	fakeBridge(t, sock, nil, func(map[string]any) string { return `{"ok":true,"result":{"ok":1}}` })
	code, stdout, stderr := runClient(t, map[string]string{"ZEOKEEL_BRIDGE_DIR": dir}, "crm.customer.create")
	if code != 0 || strings.TrimSpace(stdout) != `{"ok":1}` {
		t.Fatalf("自动发现 socket 失败: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestRunBusinessErrors(t *testing.T) {
	cases := []struct {
		name     string
		response string
		wantCode int
		wantErr  string
	}{
		{"forbidden", `{"ok":false,"error":{"code":"forbidden","message":"能力不在 allowedCaps 内"}}`, 3, "zeokeel-call: forbidden: 能力不在 allowedCaps 内"},
		{"conflict", `{"ok":false,"error":{"code":"conflict","message":"任务已进入终态，桥已销毁"}}`, 5, "conflict: 任务已进入终态"},
		{"not_found", `{"ok":false,"error":{"code":"not_found","message":"客户不存在"}}`, 4, "not_found: 客户不存在"},
		{"unavailable", `{"ok":false,"error":{"code":"unavailable","message":"服务暂不可用"}}`, 6, "unavailable: 服务暂不可用"},
		{"internal", `{"ok":false,"error":{"code":"internal","message":"内部错误"}}`, 1, "internal: 内部错误"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			sock := filepath.Join(dir, "bridge.sock")
			writeToken(t, dir, "tok")
			fakeBridge(t, sock, nil, func(map[string]any) string { return tc.response })
			code, stdout, stderr := runClient(t, map[string]string{"ZEOKEEL_BRIDGE_DIR": dir}, "crm.customer.create", `{}`)
			if code != tc.wantCode {
				t.Fatalf("退出码 = %d，期望 %d；stderr=%q", code, tc.wantCode, stderr)
			}
			if stdout != "" {
				t.Errorf("失败时 stdout 应为空: %q", stdout)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr = %q，应包含 %q", stderr, tc.wantErr)
			}
		})
	}
}

func TestRunInputAndUsageErrors(t *testing.T) {
	dir := t.TempDir()
	// 非法 JSON 参数：不连接即失败（exit 2）。
	code, _, stderr := runClient(t, map[string]string{"ZEOKEEL_BRIDGE_DIR": dir}, "crm.customer.create", `{"name":`)
	if code != 2 || !strings.Contains(stderr, "invalid_input") {
		t.Fatalf("非法 JSON 参数: code=%d stderr=%q", code, stderr)
	}
	// --help：退出码 0。
	code, _, stderr = runClient(t, nil, "--help")
	if code != 0 || !strings.Contains(stderr, "用法") {
		t.Fatalf("--help: code=%d stderr=%q", code, stderr)
	}
	// 缺少参数：exit 2。
	code, _, stderr = runClient(t, nil)
	if code != 2 || !strings.Contains(stderr, "用法") {
		t.Fatalf("缺参数: code=%d stderr=%q", code, stderr)
	}
	// 参数过多：exit 2。
	code, _, _ = runClient(t, nil, "a", "{}", "extra")
	if code != 2 {
		t.Fatalf("参数过多: code=%d", code)
	}
}

func TestRunUnavailablePaths(t *testing.T) {
	// 缺 token 文件：exit 6，且提示未在任务卡沙箱/桥未注入。
	dir := t.TempDir()
	code, _, stderr := runClient(t, map[string]string{"ZEOKEEL_BRIDGE_DIR": dir}, "crm.customer.create")
	if code != 6 || !strings.Contains(stderr, "unavailable") || !strings.Contains(stderr, "桥 token") {
		t.Fatalf("缺 token: code=%d stderr=%q", code, stderr)
	}
	// token 文件为空：exit 6。
	writeToken(t, dir, "  \n")
	code, _, stderr = runClient(t, map[string]string{"ZEOKEEL_BRIDGE_DIR": dir}, "crm.customer.create")
	if code != 6 || !strings.Contains(stderr, "token 文件为空") {
		t.Fatalf("空 token: code=%d stderr=%q", code, stderr)
	}
	// 有 token 但无 socket：exit 6。
	writeToken(t, dir, "tok")
	code, _, stderr = runClient(t, map[string]string{"ZEOKEEL_BRIDGE_DIR": dir}, "crm.customer.create")
	if code != 6 || !strings.Contains(stderr, "桥 socket") || !strings.Contains(stderr, "桥未注入") {
		t.Fatalf("缺 socket: code=%d stderr=%q", code, stderr)
	}
	// 多个 socket 且无 bridge.sock：要求显式指定。
	dir2 := t.TempDir()
	writeToken(t, dir2, "tok")
	for _, n := range []string{"a.sock", "b.sock"} {
		ln, err := net.Listen("unix", filepath.Join(dir2, n))
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
	}
	code, _, stderr = runClient(t, map[string]string{"ZEOKEEL_BRIDGE_DIR": dir2}, "crm.customer.create")
	if code != 6 || !strings.Contains(stderr, "多个桥 socket") {
		t.Fatalf("多 socket: code=%d stderr=%q", code, stderr)
	}
	// 无法连接（socket 文件存在但无人监听）：exit 6。
	dir3 := t.TempDir()
	writeToken(t, dir3, "tok")
	dead := filepath.Join(dir3, "bridge.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: dead, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false) // 关闭监听但保留 socket 文件（模拟监听已退出/残留 socket）
	_ = ln.Close()
	code, _, stderr = runClient(t, map[string]string{"ZEOKEEL_BRIDGE_DIR": dir3}, "crm.customer.create")
	if code != 6 || !strings.Contains(stderr, "无法连接沙箱桥") {
		t.Fatalf("无法连接: code=%d stderr=%q", code, stderr)
	}
}

func TestRunBadResponse(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "bridge.sock")
	writeToken(t, dir, "tok")
	fakeBridge(t, sock, nil, func(map[string]any) string { return "not-json" })
	code, _, stderr := runClient(t, map[string]string{"ZEOKEEL_BRIDGE_DIR": dir}, "crm.customer.create")
	if code != 6 || !strings.Contains(stderr, "读取桥响应失败") {
		t.Fatalf("非法响应: code=%d stderr=%q", code, stderr)
	}
}

func TestExitCodeFor(t *testing.T) {
	want := map[string]int{"invalid_input": 2, "forbidden": 3, "not_found": 4, "conflict": 5, "unavailable": 6, "unauthenticated": 7, "weird": 1}
	for code, w := range want {
		if got := exitCodeFor(code); got != w {
			t.Errorf("exitCodeFor(%q) = %d，期望 %d", code, got, w)
		}
	}
}
