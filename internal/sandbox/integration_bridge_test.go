package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 真实沙箱桥注入端到端测试（20.3.11）：
//   - init 在 pivot_root 后把宿主桥 socket bind 到 /run/zeokeel/<task_id>.sock（并建 bridge.sock 链接），
//     写 /run/zeokeel/token（0600，属主=映射后的 host_uid，沙箱内 uid 0）；执行结束无宿主挂载残留；
//   - 沙箱内真实 /usr/local/bin/zeokeel-call 客户端（Go 静态二进制）经桥调用 Handler：
//     验证 SO_PEERCRED（沙箱 uid 0=host_uid 与任务 host_uid 匹配）、token、allowedCaps、终态/未允许能力拒绝、
//     错误业务化退出码；token 不进入用户命令环境/审计。
// 需要 root + userns/overlay/pivot_root（与其它集成测试一致）；不满足自动 Skip。

// callClientBinary 构建静态 zeokeel-call 客户端（每个测试构建一次到 t.TempDir；仅桥集成测试使用）。
func callClientBinary(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("short 模式跳过桥集成测试")
	}
	bin := filepath.Join(t.TempDir(), "zeokeel-call")
	cmd := exec.Command("go", "build", "-trimpath", "-o", bin, "./zeokeel-call")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("无法构建 zeokeel-call 客户端（需要 go 工具链与可写 GOCACHE）: %v\n%s", err, out)
	}
	return bin
}

func randomBridgeToken(t *testing.T) string {
	t.Helper()
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func TestIntegrationBridgeInjectionEndToEnd(t *testing.T) {
	f := newFixture(t)
	client := callClientBinary(t)
	// 把真实 zeokeel-call 客户端放进最小 rootfs 的 /usr/local/bin/zeokeel-call（0755）。
	binDir := filepath.Join(f.base, "rootfs", f.sha, "usr", "local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	copyFile(t, client, filepath.Join(binDir, "zeokeel-call"), 0o755)

	// socket 目录用可穿越的短路径（traversableTempDir）：unix sun_path 上限 108 字节（Bridge 限制 ≤100）；生产默认 /run/zeokeel 足够短。
	sockDir := traversableTempDir(t)
	if err := os.Chmod(sockDir, 0o711); err != nil {
		t.Fatal(err)
	}
	uid := uint32(100001)
	taskID := "0193a5c0-0000-7000-8000-00000000b001"
	token := randomBridgeToken(t)
	var mu sync.Mutex
	type callRecord struct{ task, capability, input string }
	var calls []callRecord
	bridge := NewBridge(BridgeOptions{
		SocketDir: sockDir,
		Handler: func(ctx context.Context, task, capability string, input json.RawMessage) (json.RawMessage, error) {
			mu.Lock()
			calls = append(calls, callRecord{task: task, capability: capability, input: string(input)})
			mu.Unlock()
			if capability == "crm.customer.notfound" {
				return nil, contract.Errorf(contract.CodeNotFound, "客户不存在")
			}
			return json.RawMessage(`{"id":"c-1","name":"张三"}`), nil
		},
	})
	defer bridge.Close()
	allowed := map[string]bool{"crm.customer.create": true, "crm.customer.notfound": true}
	sock, err := bridge.AddTask(context.Background(), BridgeTask{TaskID: taskID, HostUID: uid, Token: token, AllowedCaps: allowed})
	if err != nil {
		t.Fatalf("Bridge.AddTask 失败: %v", err)
	}
	if st := statFileT(t, sock); st.Uid != uid || st.Mode&0o777 != 0o600 {
		t.Fatalf("宿主桥 socket 属主/权限异常: uid=%d mode=%o（期望 %d:600）", st.Uid, st.Mode&0o777, uid)
	}
	s := f.session("rt-bridge", uid)
	mount := &BridgeMount{TaskID: taskID, SocketHostPath: sock, Token: token}
	ctx := context.Background()
	run := func(command []string, bm *BridgeMount) (*ExecResult, error) {
		return f.m.Exec(ctx, ExecRequest{Session: s, Command: command, Timeout: 30 * time.Second, Bridge: bm})
	}
	mustOK := func(name string, command []string, bm *BridgeMount) *ExecResult {
		t.Helper()
		res, err := run(command, bm)
		if err != nil {
			t.Fatalf("%s: Exec 失败: %v", name, err)
		}
		return res
	}
	// 每次执行后父进程 mountinfo 不得残留桥相关挂载（宿主 source 或沙箱 .bridge-src）。
	assertNoBridgeMountLeak := func(stage string) {
		t.Helper()
		for _, line := range readMountInfo(t) {
			if strings.Contains(line, sockDir) || strings.Contains(line, ".bridge-src") {
				t.Errorf("%s: 父 mountinfo 残留桥挂载: %s", stage, line)
			}
		}
	}

	// 1) 注入内容：/run/zeokeel 只有 bridge.sock、<task>.sock、token；无 pivot 前暂存点。
	res := mustOK("ls", []string{"/bin/helper", "ls", "/run/zeokeel"}, mount)
	if res.ExitCode != 0 {
		t.Fatalf("ls /run/zeokeel 失败: exit=%d stderr=%q", res.ExitCode, res.StderrHead)
	}
	wantLS := "ls-ok: " + taskID + ".sock,bridge.sock,token"
	if got := strings.TrimSpace(string(res.StdoutHead)); got != wantLS {
		t.Errorf("ls /run/zeokeel = %q，期望 %q", got, wantLS)
	}
	assertNoBridgeMountLeak("ls")
	// 宿主 socket 仍在（桥未销毁）。
	if fi, err := os.Stat(sock); err != nil || fi.Mode()&os.ModeSocket == 0 {
		t.Errorf("执行后宿主桥 socket 应保留: %v", err)
	}

	// 2) token 文件：0600、属主沙箱内 0（宿主 host_uid）、内容=任务 token。
	res = mustOK("stat token", []string{"/bin/helper", "stat", "/run/zeokeel/token"}, mount)
	wantTokenStat := fmt.Sprintf("stat-ok: socket=false perm=0600 uid=0 gid=0 size=%d", len(token))
	if got := strings.TrimSpace(string(res.StdoutHead)); got != wantTokenStat {
		t.Errorf("token stat = %q，期望 %q", got, wantTokenStat)
	}
	res = mustOK("read token", []string{"/bin/helper", "read", "/run/zeokeel/token"}, mount)
	if got := strings.TrimSpace(string(res.StdoutHead)); got != "read-ok: "+token {
		t.Errorf("token 内容 = %q，期望 read-ok: <token>", got)
	}
	// 3) socket：/run/zeokeel/<task>.sock 与 bridge.sock（符号链接跟随）均为 socket、0600、uid 0。
	for _, p := range []string{"/run/zeokeel/" + taskID + ".sock", "/run/zeokeel/bridge.sock"} {
		res = mustOK("stat socket", []string{"/bin/helper", "stat", p}, mount)
		want := "stat-ok: socket=true perm=0600 uid=0 gid=0 size=0"
		if got := strings.TrimSpace(string(res.StdoutHead)); got != want {
			t.Errorf("stat %s = %q，期望 %q", p, got, want)
		}
	}

	// 4) 真实 zeokeel-call 客户端成功调用：token 从 /run/zeokeel/token 读取；socket 经 bridge.sock；结果 JSON 到 stdout。
	res = mustOK("zeokeel-call create", []string{"/usr/local/bin/zeokeel-call", "crm.customer.create", `{"name":"张三"}`}, mount)
	if res.ExitCode != 0 {
		t.Fatalf("zeokeel-call 成功调用失败: exit=%d stderr=%q", res.ExitCode, res.StderrHead)
	}
	if got := strings.TrimSpace(string(res.StdoutHead)); got != `{"id":"c-1","name":"张三"}` {
		t.Errorf("zeokeel-call stdout = %q", got)
	}
	if strings.Contains(string(res.StdoutHead)+string(res.StderrHead), token) {
		t.Error("zeokeel-call 输出不得包含 token")
	}
	mu.Lock()
	if len(calls) != 1 || calls[0].task != taskID || calls[0].capability != "crm.customer.create" || calls[0].input != `{"name":"张三"}` {
		t.Fatalf("Handler 入参异常: %+v", calls)
	}
	mu.Unlock()
	assertNoBridgeMountLeak("zeokeel-call")

	// 5) 能力不在任务卡 allowedCaps：桥在 Handler 之前拒绝（forbidden，退出码 3，stdout 空）。
	res = mustOK("zeokeel-call disallowed", []string{"/usr/local/bin/zeokeel-call", "billing.account.read", `{}`}, mount)
	if res.ExitCode != 3 {
		t.Errorf("越权能力退出码 = %d，期望 3（stderr=%q）", res.ExitCode, res.StderrHead)
	}
	if strings.TrimSpace(string(res.StdoutHead)) != "" {
		t.Errorf("越权调用 stdout 应为空: %q", res.StdoutHead)
	}
	if se := string(res.StderrHead); !strings.Contains(se, "forbidden") || !strings.Contains(se, "allowedCaps") {
		t.Errorf("越权 stderr 应业务化说明 allowedCaps: %q", se)
	}
	mu.Lock()
	if len(calls) != 1 {
		t.Errorf("越权能力不应进入 Handler，实际调用数=%d", len(calls))
	}
	mu.Unlock()

	// 6) Handler 返回 contract.Error：错误码/消息业务化透传到客户端（not_found → 退出码 4）。
	res = mustOK("zeokeel-call notfound", []string{"/usr/local/bin/zeokeel-call", "crm.customer.notfound", `{}`}, mount)
	if res.ExitCode != 4 || !strings.Contains(string(res.StderrHead), "not_found") || !strings.Contains(string(res.StderrHead), "客户不存在") {
		t.Errorf("not_found 透传异常: exit=%d stderr=%q", res.ExitCode, res.StderrHead)
	}

	// 7) 跨任务隔离/身份不匹配：任务声明 host_uid=100002，而沙箱内进程宿主 uid=100001。
	//    这里 socket 属主=100002:0600 → 沙箱内 100001 进程在 connect 阶段即被 VFS 拒绝（EACCES，客户端 unavailable）；
	//    若对端能连上（如宿主 root），SO_PEERCRED 再拒绝（见 TestBridgeEndToEnd / cmd 适配测试）。两种路径都不进入 Handler。
	task2 := "0193a5c0-0000-7000-8000-00000000b002"
	token2 := randomBridgeToken(t)
	sock2, err := bridge.AddTask(context.Background(), BridgeTask{TaskID: task2, HostUID: 100002, Token: token2, AllowedCaps: allowed})
	if err != nil {
		t.Fatalf("AddTask task2 失败: %v", err)
	}
	mount2 := &BridgeMount{TaskID: task2, SocketHostPath: sock2, Token: token2}
	res = mustOK("zeokeel-call peer mismatch", []string{"/usr/local/bin/zeokeel-call", "crm.customer.create", `{}`}, mount2)
	if res.ExitCode == 0 {
		t.Errorf("host_uid 不匹配的任务不应可调用: stdout=%q", res.StdoutHead)
	}
	if se := string(res.StderrHead); !strings.Contains(se, "permission denied") && !strings.Contains(se, "forbidden") && !strings.Contains(se, "SO_PEERCRED") {
		t.Errorf("身份不匹配应被拒绝（socket 属主隔离或 SO_PEERCRED）: exit=%d stderr=%q", res.ExitCode, se)
	}
	mu.Lock()
	if len(calls) != 2 { // 仅 notfound 那次新增；不匹配/越权均未进入 Handler
		t.Errorf("SO_PEERCRED 不匹配不应进入 Handler，调用数=%d", len(calls))
	}
	mu.Unlock()

	// 8) token 不匹配：沙箱内经 workspace 写错误 token 文件，客户端 --token-file 指向它 → forbidden。
	res = mustOK("write bad token", []string{"/bin/helper", "write", "/mnt/workspace/bad.tok", "wrong-token"}, mount)
	if res.ExitCode != 0 {
		t.Fatalf("写 bad.token 失败: %q", res.StderrHead)
	}
	res = mustOK("zeokeel-call bad token", []string{"/usr/local/bin/zeokeel-call", "--token-file", "/mnt/workspace/bad.tok", "crm.customer.create", `{}`}, mount)
	if res.ExitCode != 3 || !strings.Contains(string(res.StderrHead), "token 校验失败") {
		t.Errorf("错误 token 应 forbidden: exit=%d stderr=%q", res.ExitCode, res.StderrHead)
	}

	// 9) 未注入桥（Bridge=nil）：/run/zeokeel 为空；zeokeel-call 报桥未接入（退出码 6，不泄露内部细节）。
	res = mustOK("no bridge ls", []string{"/bin/helper", "ls", "/run/zeokeel"}, nil)
	if got := strings.TrimSpace(string(res.StdoutHead)); got != "ls-ok:" {
		t.Errorf("未注入桥时 /run/zeokeel 应为空: %q", got)
	}
	res = mustOK("no bridge call", []string{"/usr/local/bin/zeokeel-call", "crm.customer.create", `{}`}, nil)
	if res.ExitCode != 6 || !strings.Contains(string(res.StderrHead), "unavailable") || !strings.Contains(string(res.StderrHead), "桥未注入") {
		t.Errorf("未注入桥时客户端应 unavailable(6): exit=%d stderr=%q", res.ExitCode, res.StderrHead)
	}

	// 10) 终态/销毁：RemoveTask 后宿主 socket 删除；再以旧挂载执行应在创建命名空间前失败（不允许缺桥运行）。
	if err := bridge.RemoveTask(context.Background(), taskID); err != nil {
		t.Fatalf("RemoveTask 失败: %v", err)
	}
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Errorf("RemoveTask 后宿主 socket 应删除: %v", err)
	}
	if res, err := run([]string{"/bin/helper", "probe"}, mount); err == nil || res != nil {
		t.Errorf("桥 socket 已销毁时带 Bridge 的执行应失败: res=%+v err=%v", res, err)
	}
	assertNoBridgeMountLeak("remove")
	_ = os.Remove(filepath.Join(f.base, "users", "user-1", "workspace", "bad.tok"))

	// 11) 反复注入/退出无残留：同一 Bridge 再跑 2 次客户端调用（新任务 socket），父 mountinfo 持续干净。
	task3 := "0193a5c0-0000-7000-8000-00000000b003"
	token3 := randomBridgeToken(t)
	sock3, err := bridge.AddTask(context.Background(), BridgeTask{TaskID: task3, HostUID: uid, Token: token3, AllowedCaps: allowed})
	if err != nil {
		t.Fatalf("AddTask task3 失败: %v", err)
	}
	mount3 := &BridgeMount{TaskID: task3, SocketHostPath: sock3, Token: token3}
	for i := 0; i < 2; i++ {
		res = mustOK("repeat call", []string{"/usr/local/bin/zeokeel-call", "crm.customer.create", `{"n":1}`}, mount3)
		if res.ExitCode != 0 {
			t.Fatalf("重复调用 #%d 失败: exit=%d stderr=%q", i, res.ExitCode, res.StderrHead)
		}
		assertNoBridgeMountLeak(fmt.Sprintf("repeat-%d", i))
	}
}
