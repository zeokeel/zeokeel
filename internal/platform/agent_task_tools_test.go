package platform

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// wait_until 参数（第 21.8.1 节，ADR-473）：at 或 delaySeconds 二选一，1 分钟–7 天；超过 7 天报 validation_failed。
func TestAgentParseWaitUntil(t *testing.T) {
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	ok := []struct {
		in   string
		want time.Time
	}{
		{`{"delaySeconds":60}`, now.Add(time.Minute)},
		{`{"delaySeconds":604800,"reason":"等对方回复"}`, now.Add(7 * 24 * time.Hour)},
		{`{"at":"2026-12-20T09:00:00+08:00"}`, time.Date(2026, 12, 20, 1, 0, 0, 0, time.UTC)},
	}
	for _, c := range ok {
		w, err := agentParseWaitUntil(json.RawMessage(c.in), now)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if !w.At.Equal(c.want) {
			t.Fatalf("%s: at=%s want %s", c.in, w.At, c.want)
		}
	}
	bad := []struct{ in, msg string }{
		{`{}`, "at 或 delaySeconds"},
		{`{"at":"2026-12-20T09:00:00Z","delaySeconds":60}`, "只能给出一个"},
		{`{"delaySeconds":30}`, "至少"},
		{`{"delaySeconds":604801}`, "7 天"},
		{`{"at":"2026-12-27T09:00:01Z"}`, "7 天"},
		{`{"at":"2026-12-19T08:00:00Z"}`, "至少"},
		{`{"at":"明天"}`, "RFC 3339"},
	}
	for _, c := range bad {
		_, err := agentParseWaitUntil(json.RawMessage(c.in), now)
		ce := contract.AsError(err)
		if ce == nil || ce.Code != contract.CodeValidationFailed || !strings.Contains(ce.Message, c.msg) {
			t.Fatalf("%s: err=%v，want validation_failed 含 %q", c.in, err, c.msg)
		}
	}
}

// 定时唤醒是 waiting_external 的一种（waiting_for.id = timer），上限 7 天；其他外部等待仍为 24 小时。
func TestTimerWaitingTTL(t *testing.T) {
	now := time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	if _, err := NewWaitingFor(WaitingExternal, agentTimerWaitID, 7*24*time.Hour, now); err != nil {
		t.Fatalf("定时唤醒 7 天应允许: %v", err)
	}
	if _, err := NewWaitingFor(WaitingExternal, agentTimerWaitID, 7*24*time.Hour+time.Second, now); err == nil {
		t.Fatal("定时唤醒超过 7 天应拒绝")
	}
	if _, err := NewWaitingFor(WaitingExternal, "browser", 48*time.Hour, now); err == nil {
		t.Fatal("其他外部等待超过 24 小时应拒绝")
	}
	w := WaitingFor{Type: WaitingExternal, ID: agentTimerWaitID, ExpiresAt: now.Add(6 * 24 * time.Hour)}
	if _, err := NormalizeWaitingFor(&w, now); err != nil {
		t.Fatalf("显式 expiresAt 6 天应允许: %v", err)
	}
	if err := ValidateTransition(TransitionRequest{From: TaskRunning, To: TaskWaitingExternal, Trigger: TriggerWaitExternal, Waiting: &w, Now: now}); err != nil {
		t.Fatalf("进入定时唤醒等待应合法: %v", err)
	}
}

func TestAgentParseSpawnTask(t *testing.T) {
	sp, err := agentParseSpawnTask(json.RawMessage(`{"goal":"每周一整理上周回款\n并发给我"}`))
	if err != nil || sp.Title != "每周一整理上周回款" || !strings.HasPrefix(sp.Goal, "每周一") {
		t.Fatalf("spawn_task 解析: %+v %v", sp, err)
	}
	for _, in := range []string{`{}`, `{"goal":"  "}`, `{"goal":"` + strings.Repeat("长", maxAgentSubtaskGoal+1) + `"}`} {
		if _, err := agentParseSpawnTask(json.RawMessage(in)); err == nil {
			t.Fatalf("%s 应报错", in[:min(len(in), 40)])
		}
	}
}

// 子任务（只读）不能使用任务工具与后台命令工具（ADR-469、ADR-473）。
func TestAgentSubtaskCannotUseTaskTools(t *testing.T) {
	for _, n := range []string{AgentToolSpawnTask, AgentToolTaskStatus, AgentToolWaitUntil, AgentToolShellExec, AgentToolShellOutput, AgentToolShellKill} {
		if agentSubtaskToolAllowed(n, nil) {
			t.Errorf("子任务不应允许 %s", n)
		}
		if !isAgentMetaTool(n) {
			t.Errorf("%s 应是元工具", n)
		}
	}
}

func TestAgentParseShellExec(t *testing.T) {
	cmd, timeout, wait, err := agentParseShellExec(agentToolCall{Input: json.RawMessage(`{"command":"make build"}`)})
	if err != nil || cmd != "make build" || timeout != agentShellJobDefaultTimeout || !wait {
		t.Fatalf("默认值: %q %s %v %v", cmd, timeout, wait, err)
	}
	_, timeout, wait, err = agentParseShellExec(agentToolCall{Input: json.RawMessage(`{"command":"sleep 1","timeoutMs":7200000,"wait":false}`)})
	if err != nil || timeout != 2*time.Hour || wait {
		t.Fatalf("显式参数: %s %v %v", timeout, wait, err)
	}
	for _, in := range []string{`{}`, `{"command":"x","timeoutMs":500}`, `{"command":"x","timeoutMs":7200001}`} {
		if _, _, _, err := agentParseShellExec(agentToolCall{Input: json.RawMessage(in)}); err == nil {
			t.Fatalf("%s 应报错", in)
		}
	}
}
