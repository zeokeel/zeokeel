package e2e

// 运维命令与应用删除的端到端验收（第 15.2 节、第 4.4 节、第 6.19.2 节）：
//   - zeokeel rotate-kek 之后，只配置新 KEK 的实例仍能启动（解密全部 DEK 与签名私钥）、登录并调用能力；
//   - platform.app.delete 经 app.delete 任务完成删除（实例确认卸载 → 等待 60 秒 → DROP → 状态 deleted）。

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/run"
)

// startServe 以给定配置启动另一个 serve 实例，返回其 base URL。
func (e *env) startServe(cfg string, port int) string {
	e.t.Helper()
	logf, err := os.Create(cfg + ".log")
	require.NoError(e.t, err)
	srv := exec.Command(e.bin, "serve", "--config", cfg)
	srv.Stdout, srv.Stderr = logf, logf
	srv.Dir = repoRoot(e.t)
	require.NoError(e.t, srv.Start())
	e.t.Cleanup(func() {
		_ = srv.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		run.Go(context.Background(), "serve2-wait", func(context.Context) error { _ = srv.Wait(); close(done); return nil }, nil)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = srv.Process.Kill()
		}
		logf.Close()
		if e.t.Failed() {
			b, _ := os.ReadFile(logf.Name())
			e.t.Logf("第二个 serve 日志：\n%s", b)
		}
	})
	base := fmt.Sprintf("http://localhost:%d", port)
	e.eventually(30*time.Second, "第二个 serve 就绪", func() bool {
		resp, err := http.Get(base + "/readyz")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == 200
	})
	return base
}

func TestRotateKEKThenServe(t *testing.T) {
	e := setup(t)
	raw, err := os.ReadFile(e.cfg)
	require.NoError(t, err)
	oldKEK := filepath.Join(e.dir, "kek")
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	newKEK := filepath.Join(e.dir, "kek_v2")
	require.NoError(t, os.WriteFile(newKEK, []byte(base64.StdEncoding.EncodeToString(k)), 0o600))

	// 轮换：配置同时列出新旧版本。
	dual := filepath.Join(e.dir, "dual.yaml")
	require.NoError(t, os.WriteFile(dual, []byte(strings.Replace(string(raw), "kek_file: "+oldKEK,
		"kek_files: [{version: 1, file: "+oldKEK+"}, {version: 2, file: "+newKEK+"}]", 1)), 0o600))
	out, err := exec.Command(e.bin, "rotate-kek", "--config", dual, "--new-kek-file", newKEK).CombinedOutput()
	require.NoError(t, err, string(out))
	require.Contains(t, string(out), "已用 KEK 版本 2 重新加密")

	// 删除旧版本后，只含新 KEK 的实例能启动、登录并调用能力。
	port := freePort(t)
	only := filepath.Join(e.dir, "only-v2.yaml")
	cfg := strings.Replace(string(raw), "kek_file: "+oldKEK, "kek_files: [{version: 2, file: "+newKEK+"}]", 1)
	cfg = strings.Replace(cfg, strings.TrimPrefix(e.base, "http://localhost"), fmt.Sprintf(":%d", port), -1)
	require.NoError(t, os.WriteFile(only, []byte(cfg), 0o600))
	out, err = exec.Command(e.bin, "doctor", "--config", only).CombinedOutput()
	require.NoError(t, err, "doctor：\n%s", out)
	e2 := *e
	e2.base = e.startServe(only, port)
	sid := e2.login("admin", adminPass)
	e2.mustCall(sid, "platform.system.status", map[string]any{})
}

func TestAppDeleteEndToEnd(t *testing.T) {
	e := setup(t)
	sid := e.login("admin", adminPass)
	e.createApp(sid, "memo", "备忘", maintDSL)
	res := e.confirm(sid, "platform.app.delete", map[string]any{"key": "memo", "exportBackup": true})
	require.Equal(t, "deleting", res["status"], "%v", res)
	jobID, _ := res["jobId"].(string)
	require.NotEmpty(t, jobID)
	job := e.waitJobFor(sid, jobID, 180*time.Second)
	require.Equal(t, "succeeded", job["status"], "%v", job)
	result, _ := job["result"].(map[string]any)
	backup, _ := result["backup"].(map[string]any)
	require.Contains(t, backup["content"], "zeokeel.app-bundle/v1")
	_, got := e.call(sid, "platform.app.get", map[string]any{"key": "memo"})
	require.Equal(t, "deleted", got["status"], "%v", got)

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e.super)
	require.NoError(t, err)
	defer conn.Close(ctx)
	var n int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'app_memo%'`).Scan(&n))
	require.Zero(t, n)
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM pg_roles WHERE rolname LIKE 'zeokeel_app_memo_%'`).Scan(&n))
	require.Zero(t, n)
}

// waitJobFor 同 waitJob，可指定等待上限（app.delete 按规格在实例确认后再等待 60 秒）。
func (e *env) waitJobFor(sid, id string, d time.Duration) map[string]any {
	e.t.Helper()
	var job map[string]any
	e.eventually(d, "任务 "+id+" 结束", func() bool {
		job = e.callOK(sid, "platform.job.get", map[string]any{"id": id})
		s, _ := job["status"].(string)
		return s == "succeeded" || s == "failed" || s == "dead" || s == "cancelled"
	})
	return job
}
