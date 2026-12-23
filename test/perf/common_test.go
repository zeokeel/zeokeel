package perf

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func envWithout(env []string, key string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		if !strings.HasPrefix(e, key+"=") {
			out = append(out, e)
		}
	}
	return out
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// test/lib/common.sh（S4）：POSIX sh 共用库提供 GO 默认值、repo_root 与 wait_ready（/readyz 轮询）。
func TestTestLibCommon(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("没有 sh")
	}
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("没有 curl")
	}
	lib, err := filepath.Abs("../lib/common.sh")
	if err != nil {
		t.Fatal(err)
	}
	run := func(script string, args ...string) (string, string, error) {
		cmd := exec.Command(sh, append([]string{"-c", script}, args...)...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		return stdout.String(), stderr.String(), err
	}

	t.Run("语法", func(t *testing.T) {
		for _, shell := range []string{"sh", "bash"} {
			bin, err := exec.LookPath(shell)
			if err != nil {
				continue
			}
			if out, err := exec.Command(bin, "-n", lib).CombinedOutput(); err != nil {
				t.Errorf("%s -n common.sh 失败：%v\n%s", shell, err, out)
			}
		}
	})

	t.Run("GO 默认值与覆盖", func(t *testing.T) {
		cmd := exec.Command(sh, "-c", `. "$1"; printf '%s' "$GO"`, "sh", lib)
		cmd.Env = envWithout(os.Environ(), "GO")
		out, err := cmd.CombinedOutput()
		if err != nil || string(out) != "go" {
			t.Fatalf("GO 默认值应为 go：out=%q err=%v", out, err)
		}
		cmd = exec.Command(sh, "-c", `. "$1"; printf '%s' "$GO"`, "sh", lib)
		cmd.Env = append(envWithout(os.Environ(), "GO"), "GO=my-go")
		out, err = cmd.CombinedOutput()
		if err != nil || string(out) != "my-go" {
			t.Fatalf("GO 应可被环境变量覆盖：out=%q err=%v", out, err)
		}
	})

	t.Run("repo_root", func(t *testing.T) {
		tmp := t.TempDir()
		if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module example.com/x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		scriptPath := filepath.Join(tmp, "a", "b", "script.sh")
		if err := os.MkdirAll(filepath.Dir(scriptPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		// 调用脚本位于 <root>/a/b/script.sh：由脚本位置推出仓库根
		out, stderr, err := run(`. "$1"; repo_root`, scriptPath, lib)
		if err != nil {
			t.Fatalf("repo_root 失败：%v\n%s", err, stderr)
		}
		want, _ := filepath.EvalSymlinks(tmp)
		got, _ := filepath.EvalSymlinks(strings.TrimSpace(out))
		if got != want {
			t.Errorf("repo_root（脚本位置）= %q，期望 %q", out, want)
		}
		// 无法从脚本位置推出（$0 为 sh）时回退到当前目录
		cmd := exec.Command(sh, "-c", `. "$1"; repo_root`, "sh", lib)
		cmd.Dir = tmp
		outBytes, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("repo_root 回退失败：%v\n%s", err, outBytes)
		}
		got, _ = filepath.EvalSymlinks(strings.TrimSpace(string(outBytes)))
		if got != want {
			t.Errorf("repo_root（回退当前目录）= %q，期望 %q", outBytes, want)
		}
	})

	t.Run("wait_ready 轮询到 200", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/readyz" {
				http.NotFound(w, r)
				return
			}
			if hits.Add(1) < 3 {
				http.Error(w, "not ready", http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()
		if _, stderr, err := run(`. "$1"; wait_ready "$2" 5 0.05`, "sh", lib, srv.URL+"/readyz"); err != nil {
			t.Fatalf("wait_ready 应在第 3 次返回 200：%v\n%s", err, stderr)
		}
		if n := hits.Load(); n < 3 {
			t.Errorf("wait_ready 轮询次数 = %d，应至少 3 次", n)
		}
	})

	t.Run("wait_ready 超时打印最后状态", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "still not ready", http.StatusServiceUnavailable)
		}))
		defer srv.Close()
		_, stderr, err := run(`. "$1"; wait_ready "$2" 1 0.05`, "sh", lib, srv.URL+"/readyz")
		if err == nil {
			t.Fatal("wait_ready 超时应返回非 0")
		}
		for _, want := range []string{"在 1 秒内未就绪", "最后状态 HTTP 503"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("wait_ready 超时输出缺少 %q：%q", want, stderr)
			}
		}
	})

	t.Run("wait_ready 进程提前退出", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
		}))
		defer srv.Close()
		script := `. "$1"; sh -c 'exit 0' & dead=$!; wait "$dead" || true; wait_ready "$2" 5 0.05 "$dead"`
		_, stderr, err := run(script, "sh", lib, srv.URL+"/readyz")
		if err == nil || !strings.Contains(err.Error(), "exit status 2") {
			t.Fatalf("进程退出时 wait_ready 应返回 2：err=%v stderr=%s", err, stderr)
		}
		for _, want := range []string{"已退出", "最后状态 HTTP 503"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("wait_ready 进程退出输出缺少 %q：%q", want, stderr)
			}
		}
	})
}

// 各调用脚本都 source test/lib/common.sh（不再各写一份 readyz 轮询 / 硬编码 go）。
func TestTestScriptsUseCommonLib(t *testing.T) {
	for _, rel := range []string{"startup.sh", "run.sh", "../fuzz/run.sh"} {
		s := mustReadFile(t, rel)
		for _, want := range []string{"../lib/common.sh", "repo_root"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s 缺少 %q", rel, want)
			}
		}
		if rel != "startup.sh" && !strings.Contains(s, "$GO") {
			t.Errorf("%s 应使用 common.sh 提供的 $GO", rel)
		}
	}
	if s := mustReadFile(t, "startup.sh"); !strings.Contains(s, "wait_ready") {
		t.Error("test/perf/startup.sh 应调用 wait_ready")
	}
	// POSIX sh 语法（test/perf/*.sh、test/fuzz/run.sh 都是 #!/bin/sh）
	sh, err := exec.LookPath("sh")
	if err != nil {
		return
	}
	for _, rel := range []string{"../lib/common.sh", "startup.sh", "run.sh", "../fuzz/run.sh"} {
		if out, err := exec.Command(sh, "-n", rel).CombinedOutput(); err != nil {
			t.Errorf("sh -n %s 失败：%v\n%s", rel, err, out)
		}
	}
}

// 夜间压测从同一台机器以数百个用户登录，/auth/* 按客户端 IP 限流（第 9.2.1 节）：nightly.yml 开启 XFF，
// run.sh 把它传给 k6（-e XFF）与 loadgen（-xff），压测配置信任本机代理。
func TestNightlyPerfLoginsUseXFF(t *testing.T) {
	ci := mustReadFile(t, "../../.github/workflows/nightly.yml")
	i := strings.Index(ci, "nightly-perf:")
	if i < 0 {
		t.Fatal("nightly.yml 缺少 nightly-perf")
	}
	job := ci[i:]
	if j := strings.Index(job[1:], "\n  # "); j > 0 {
		job = job[:j]
	}
	if !strings.Contains(job, `XFF: "1"`) {
		t.Error(`nightly-perf 应设置 XFF: "1"`)
	}
	run := mustReadFile(t, "run.sh")
	for _, want := range []string{`-e XFF="${XFF:-}"`, `$xff`} {
		if !strings.Contains(run, want) {
			t.Errorf("run.sh 缺少 %q", want)
		}
	}
	if cfg := mustReadFile(t, "zeokeel.yaml"); !strings.Contains(cfg, `trusted_proxies: ["127.0.0.1/32"]`) {
		t.Error("test/perf/zeokeel.yaml 应信任 127.0.0.1")
	}
}

// GitHub 托管 runner（4 vCPU，zeokeel、PG、压测驱动同机）达不到第 1.5 节的验收硬件：夜间压测用 PERF_PROFILE=ci
// 缩小数据规模与速率，结果是 "本机基线"（第 15.12 节，ADR-483）；阈值不变。
func TestNightlyPerfUsesCIProfile(t *testing.T) {
	ci := mustReadFile(t, "../../.github/workflows/nightly.yml")
	i := strings.Index(ci, "nightly-perf:")
	if i < 0 {
		t.Fatal("nightly.yml 缺少 nightly-perf")
	}
	job := ci[i:]
	if j := strings.Index(job[1:], "\n  # "); j > 0 {
		job = job[:j]
	}
	for _, want := range []string{`PERF_PROFILE: ci`, `-DZEOKEEL_PERF_APPS=`, `-DZEOKEEL_PERF_USERS=`, `-DZEOKEEL_PERF_ROWS=`} {
		if !strings.Contains(job, want) {
			t.Errorf("nightly-perf 缺少 %q", want)
		}
	}
	run := mustReadFile(t, "run.sh")
	for _, want := range []string{`PERF_PROFILE`, `-e READ_RPS=`, `-e WRITE_RPS=`, `-e MCP_RPS=`, `-e ONLINE=`, `-e DURATION=`, `-rate`, `-online`} {
		if !strings.Contains(run, want) {
			t.Errorf("run.sh 缺少 %q", want)
		}
	}
	dist := mustReadFile(t, "../../cmake/Dist.cmake")
	for _, want := range []string{`ZEOKEEL_PERF_APPS`, `-apps "${ZEOKEEL_PERF_APPS}"`, `-users "${ZEOKEEL_PERF_USERS}"`, `-rows "${ZEOKEEL_PERF_ROWS}"`} {
		if !strings.Contains(dist, want) {
			t.Errorf("cmake/Dist.cmake 缺少 %q", want)
		}
	}
}

// 场景顺序：snapshot 测冷启动（serve 刚启动）且与 mcp 都依赖 10 分钟有效的 MCP 令牌，排在最前；
// 判定只读场景结果 JSON，不把同目录的 datagen 清单当结果（夜间 CI 的 MANIFEST 在 RESULT_DIR 下）。
func TestPerfRunOrderAndResultFiles(t *testing.T) {
	run := mustReadFile(t, "run.sh")
	if !strings.Contains(run, `SCENARIOS="${SCENARIOS:-snapshot mcp read write concurrent}"`) {
		t.Error("run.sh 默认场景顺序应为 snapshot mcp read write concurrent")
	}
	if strings.Contains(run, `"$RESULT_DIR"/*.json`) {
		t.Error("run.sh 不应把 RESULT_DIR 下全部 JSON（含清单）交给 perfresult")
	}
}
