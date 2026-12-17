package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/run"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func writeConfig(t *testing.T, extra string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "zeokeel.yaml")
	content := `
server:
  listen: "127.0.0.1:0"
  public_url: "https://zeokeel.example.com"
  shutdown_timeout: 2s
database:
  url: "postgres://zeokeel_runtime:pw-secret@db:5432/zeokeel"
  migrator_url: "postgres://zeokeel_migrator@db:5432/zeokeel"
security:
  kek_file: /run/secrets/kek
` + extra
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

type serveHarness struct {
	t       *testing.T
	addr    chan net.Addr
	metrics chan net.Addr
	done    chan error
	cancel  context.CancelFunc
	logs    *syncBuffer
	base    string
}

// startServe 在后台运行 serve，等待 HTTP 端口开始监听。
func startServe(t *testing.T, hooks serveHooks, args ...string) *serveHarness {
	t.Helper()
	h := &serveHarness{t: t, addr: make(chan net.Addr, 1), metrics: make(chan net.Addr, 1), done: make(chan error, 1), logs: &syncBuffer{}}
	hooks.onListening = func(api, metrics net.Addr) {
		h.addr <- api
		if metrics != nil {
			h.metrics <- metrics
		}
	}
	d := &deps{stdout: h.logs, stderr: h.logs, hooks: hooks, defaultConfigPath: "/nonexistent/zeokeel.yaml"}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	root := newRootCmd(d)
	root.SetArgs(append([]string{"serve"}, args...))
	run.Go(ctx, "serve-test", func(ctx context.Context) error {
		h.done <- root.ExecuteContext(ctx)
		return nil
	}, nil)
	select {
	case a := <-h.addr:
		h.base = "http://" + a.String()
	case err := <-h.done:
		t.Fatalf("serve 提前退出：%v\n%s", err, h.logs.String())
	// 开始监听前要为共享部署中的每个应用构建能力快照（-race 下每个约 1 秒），应用随用例增多：等待上限留足余量
	case <-time.After(30 * time.Second):
		t.Fatalf("serve 未开始监听\n%s", h.logs.String())
	}
	t.Cleanup(func() { cancel() })
	return h
}

func (h *serveHarness) wait() error {
	h.t.Helper()
	select {
	case err := <-h.done:
		return err
	case <-time.After(10 * time.Second):
		h.t.Fatalf("serve 未退出\n%s", h.logs.String())
		return nil
	}
}

func httpGet(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func recordingHooks(order *[]string, mu *sync.Mutex) serveHooks {
	rec := func(name string) serveStep {
		return func(ctx context.Context, env *serveEnv) error {
			mu.Lock()
			*order = append(*order, name)
			mu.Unlock()
			return nil
		}
	}
	return serveHooks{
		openDatabase:     rec("database"),
		loadKeys:         rec("keys"),
		registerInstance: rec("instance"),
		loadSnapshots:    rec("snapshots"),
		buildRegistry:    rec("registry"),
		startListener:    rec("listener"),
		startWorkers:     rec("workers"),
		mountRoutes:      rec("routes"),
	}
}

func TestServe_StartupOrderHealthAndShutdown(t *testing.T) {
	var order []string
	var mu sync.Mutex
	h := startServe(t, recordingHooks(&order, &mu), "--config", writeConfig(t, ""))

	mu.Lock()
	assert.Equal(t, []string{"database", "keys", "instance", "snapshots", "registry", "listener", "workers", "routes"}, order,
		"按第 3.5 节的顺序执行启动步骤")
	mu.Unlock()

	code, body := httpGet(t, h.base+"/healthz")
	assert.Equal(t, 200, code)
	assert.Contains(t, body, "ok")
	code, body = httpGet(t, h.base+"/readyz")
	assert.Equal(t, 200, code)
	assert.Contains(t, body, "ok")

	h.cancel()
	require.NoError(t, h.wait())
	logs := h.logs.String()
	assert.Contains(t, logs, `"msg":"服务已启动"`)
	assert.Contains(t, logs, `"route":"GET /healthz"`)
	assert.Contains(t, logs, "已退出")
	assert.NotContains(t, logs, "pw-secret", "日志不得包含密码")
	assert.NotContains(t, logs, "/run/secrets/kek", "日志不得包含 KEK 路径")
}

func TestServe_RolesSkipWorkers(t *testing.T) {
	var order []string
	var mu sync.Mutex
	h := startServe(t, recordingHooks(&order, &mu), "--config", writeConfig(t, ""), "--listen", "127.0.0.1:0")
	h.cancel()
	require.NoError(t, h.wait())

	order = nil
	t.Setenv("ZEOKEEL_SERVER__ROLES", "api")
	h = startServe(t, recordingHooks(&order, &mu), "--config", writeConfig(t, ""))
	mu.Lock()
	assert.NotContains(t, order, "workers", "roles 不含 worker 时不启动 worker")
	assert.Contains(t, order, "routes")
	mu.Unlock()
	h.cancel()
	require.NoError(t, h.wait())

	order = nil
	t.Setenv("ZEOKEEL_SERVER__ROLES", "worker")
	h = startServe(t, recordingHooks(&order, &mu), "--config", writeConfig(t, ""))
	mu.Lock()
	assert.Contains(t, order, "workers")
	assert.NotContains(t, order, "routes", "roles 不含 api 时不挂载 API 路由")
	mu.Unlock()
	code, _ := httpGet(t, h.base+"/healthz")
	assert.Equal(t, 200, code, "worker 实例同样提供健康检查")
	h.cancel()
	require.NoError(t, h.wait())
}

func TestServe_ReadyzReflectsChecks(t *testing.T) {
	var mu sync.Mutex
	var healthy = true
	hooks := serveHooks{openDatabase: func(ctx context.Context, env *serveEnv) error {
		env.ready.addCheck("database", func(ctx context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			if !healthy {
				return errors.New("连接失败")
			}
			return nil
		})
		return nil
	}}
	h := startServe(t, hooks, "--config", writeConfig(t, ""))
	code, _ := httpGet(t, h.base+"/readyz")
	assert.Equal(t, 200, code)

	mu.Lock()
	healthy = false
	mu.Unlock()
	code, body := httpGet(t, h.base+"/readyz")
	assert.Equal(t, 503, code)
	assert.Contains(t, body, "database")
	code, _ = httpGet(t, h.base+"/healthz")
	assert.Equal(t, 200, code, "/healthz 只表示进程存活")
	h.cancel()
	require.NoError(t, h.wait())
}

func TestReadiness(t *testing.T) {
	r := &readiness{}
	assert.Error(t, r.check(context.Background()), "启动完成前未就绪")
	r.setReady()
	assert.NoError(t, r.check(context.Background()))
	r.addCheck("x", func(context.Context) error { return errors.New("坏了") })
	err := r.check(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "x")
	r = &readiness{}
	r.setReady()
	r.setShuttingDown()
	assert.ErrorContains(t, r.check(context.Background()), "关闭")
}

func TestServe_SIGTERMWaitsForInFlightRequests(t *testing.T) {
	started := make(chan struct{})
	hooks := serveHooks{mountRoutes: func(ctx context.Context, env *serveEnv) error {
		env.mux.HandleFunc("GET /slow", func(w http.ResponseWriter, r *http.Request) {
			close(started)
			time.Sleep(500 * time.Millisecond)
			_, _ = io.WriteString(w, "finished")
		})
		return nil
	}}
	h := startServe(t, hooks, "--config", writeConfig(t, ""))

	type result struct {
		code int
		body string
		err  error
	}
	resCh := make(chan result, 1)
	run.Go(context.Background(), "slow-request", func(context.Context) error {
		resp, err := http.Get(h.base + "/slow")
		if err != nil {
			resCh <- result{err: err}
			return nil
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		resCh <- result{code: resp.StatusCode, body: string(b)}
		return nil
	}, nil)
	<-started
	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGTERM))

	res := <-resCh
	require.NoError(t, res.err)
	assert.Equal(t, 200, res.code)
	assert.Equal(t, "finished", res.body, "进行中的请求完成后才退出")
	require.NoError(t, h.wait())

	_, err := http.Get(h.base + "/healthz")
	assert.Error(t, err, "退出后不再接受请求")
}

func TestServe_ShutdownTimeout(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	hooks := serveHooks{mountRoutes: func(ctx context.Context, env *serveEnv) error {
		env.mux.HandleFunc("GET /stuck", func(w http.ResponseWriter, r *http.Request) {
			close(started)
			<-release
		})
		return nil
	}}
	t.Setenv("ZEOKEEL_SERVER__SHUTDOWN_TIMEOUT", "200ms")
	h := startServe(t, hooks, "--config", writeConfig(t, ""))
	run.Go(context.Background(), "stuck-request", func(context.Context) error {
		resp, err := http.Get(h.base + "/stuck")
		if err == nil {
			resp.Body.Close()
		}
		return nil
	}, nil)
	<-started
	start := time.Now()
	h.cancel()
	err := h.wait()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "优雅退出超时")
	assert.Less(t, time.Since(start), 2*time.Second)
}

func TestServe_StepFailureAborts(t *testing.T) {
	hooks := serveHooks{loadKeys: func(ctx context.Context, env *serveEnv) error { return errors.New("KEK 无法读取") }}
	d := &deps{stdout: &syncBuffer{}, stderr: io.Discard, hooks: hooks, defaultConfigPath: "/nonexistent"}
	root := newRootCmd(d)
	root.SetArgs([]string{"serve", "--config", writeConfig(t, "")})
	err := root.ExecuteContext(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "加载 KEK")
	assert.Contains(t, err.Error(), "KEK 无法读取")
}

func TestServe_BackgroundFailureStopsServer(t *testing.T) {
	hooks := serveHooks{startWorkers: func(ctx context.Context, env *serveEnv) error {
		env.spawn("worker", func(ctx context.Context) error {
			select {
			case <-time.After(200 * time.Millisecond):
				return errors.New("worker 崩溃")
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		return nil
	}}
	h := startServe(t, hooks, "--config", writeConfig(t, ""))
	err := h.wait()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "worker 崩溃")
}

func TestServe_InvalidConfig(t *testing.T) {
	d := &deps{stdout: io.Discard, stderr: io.Discard, defaultConfigPath: "/nonexistent"}
	root := newRootCmd(d)
	root.SetArgs([]string{"serve"})
	err := root.ExecuteContext(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "server.public_url")
}

func TestServe_MetricsOnMainPortRestrictedToTrustedProxies(t *testing.T) {
	h := startServe(t, serveHooks{}, "--config", writeConfig(t, ""))
	code, _ := httpGet(t, h.base+"/metrics")
	assert.Equal(t, 403, code, "trusted_proxies 为空时拒绝")
	h.cancel()
	require.NoError(t, h.wait())

	t.Setenv("ZEOKEEL_SERVER__TRUSTED_PROXIES", "127.0.0.0/8")
	h = startServe(t, serveHooks{}, "--config", writeConfig(t, ""))
	httpGet(t, h.base+"/healthz") // client_golang 不输出没有序列的指标族
	code, body := httpGet(t, h.base+"/metrics")
	assert.Equal(t, 200, code)
	assert.Contains(t, body, "zeokeel_http_requests_total")
	h.cancel()
	require.NoError(t, h.wait())
}

func TestServe_SeparateMetricsListener(t *testing.T) {
	t.Setenv("ZEOKEEL_OBSERVABILITY__METRICS_LISTEN", "127.0.0.1:0")
	h := startServe(t, serveHooks{}, "--config", writeConfig(t, ""))
	var maddr net.Addr
	select {
	case maddr = <-h.metrics:
	case <-time.After(2 * time.Second):
		t.Fatal("未启动独立的指标端口")
	}
	code, body := httpGet(t, fmt.Sprintf("http://%s/metrics", maddr))
	assert.Equal(t, 200, code)
	assert.True(t, strings.Contains(body, "zeokeel_confirmations_pending"))
	code, _ = httpGet(t, h.base+"/metrics")
	assert.Equal(t, 404, code, "配置独立端口后主端口不提供 /metrics")
	h.cancel()
	require.NoError(t, h.wait())
}
