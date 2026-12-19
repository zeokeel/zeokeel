package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/httpx"
	"github.com/zeokeel/zeokeel/internal/obs"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/run"
)

// serveEnv 是 serve 各启动步骤共享的运行环境。各模块实现后，在对应步骤中把自己的实例放入（或扩展）这里。
type serveEnv struct {
	cfg      *config.Config
	log      *slog.Logger
	metrics  *obs.Metrics
	registry *obs.Registry
	outbound *outbound.Client
	// mux 是主端口的路由；api 角色的路由在 mountRoutes 中挂载。
	mux *http.ServeMux
	// ready 汇总 /readyz 的检查项（数据库可连接、快照已加载、listen 连接正常等）。
	ready *readiness
	// spawn 启动后台任务（worker、listen 连接等）；任务在退出时收到取消，返回非取消错误会使进程退出。
	spawn func(name string, fn func(ctx context.Context) error)
}

// serveStep 是一个启动步骤。
type serveStep func(ctx context.Context, env *serveEnv) error

// serveHooks 是第 3.5 节启动顺序中各步骤的注入点，生产实现见 wire.go 的 productionHooks（wiring 的同名方法）。
// 为 nil 的步骤跳过（测试只注入需要的步骤）。/readyz 在全部步骤完成后才就绪（setReady），因此第 6 步完成即满足
// "快照已加载"；其余就绪检查项由各步骤以 ready.addCheck 登记。
type serveHooks struct {
	// 第 3 步：建立连接池；检查 PG 版本 ≥ 19.0 与平台库结构版本（store.VerifyStartup，第 15.4 节兼容规则）；
	// 登记就绪检查 "database"。
	openDatabase serveStep
	// 第 4 步：加载 KEK，解密全部 DEK。
	loadKeys serveStep
	// 第 5 步：登记实例（platform.instance）并维持心跳；创建平台领域服务。
	registerInstance serveStep
	// 第 6 步：并行加载全部 active 应用的快照（每个应用独立失败）。
	loadSnapshots serveStep
	// 第 7 步：构建能力注册表快照（平台能力 + 每个已加载应用的能力）。
	buildRegistry serveStep
	// 第 8 步：启动 listen 连接（LISTEN zeokeel_events, zeokeel_jobs, zeokeel_outbox）并分发事件；
	// 登记就绪检查 "listener"：断开超过 30 秒时 /readyz 失败（第 15.11 节）。
	startListener serveStep
	// 第 9 步：启动 worker（仅 server.roles 含 worker）：任务处理器、流程、outbox 分发器与调度器。
	startWorkers serveStep
	// 第 10 步之前：挂载 API 路由（仅 server.roles 含 api）：web、httpapi、mcpserver、oauth、auth。
	mountRoutes serveStep

	// onListening 在 HTTP 端口开始监听后调用（测试用）；metrics 为独立指标端口，未配置时为 nil。
	onListening func(api, metrics net.Addr)
}

func newServeCmd(d *deps, g *globalFlags) *cobra.Command {
	var listen string
	c := &cobra.Command{
		Use:   "serve",
		Short: "启动服务",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			overrides := map[string]any{}
			if listen != "" {
				overrides["server.listen"] = listen
			}
			// 第 1 步：加载并校验配置。
			cfg, err := config.Load(config.Options{
				File: g.configFile, DefaultPath: d.defaultConfigPath, Environ: d.env(), Overrides: overrides,
			})
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGTERM, os.Interrupt)
			defer stop()
			return runServe(ctx, d, cfg)
		},
	}
	c.Flags().StringVar(&listen, "listen", "", "覆盖 server.listen（如 :8080）")
	return c
}

// runServe 按第 3.5 节的顺序启动服务，ctx 取消（SIGTERM）后优雅退出（第 3.4 节）。
func runServe(ctx context.Context, d *deps, cfg *config.Config) (retErr error) {
	// 第 2 步：初始化日志、指标、追踪。
	instance := instanceName()
	log, err := obs.NewLogger(d.stdout, obs.LogOptions{
		Level: cfg.Observability.LogLevel, Format: cfg.Observability.LogFormat, Instance: instance,
	})
	if err != nil {
		return err
	}
	bi := readBuildInfo()
	log.Info("配置已加载", "version", bi.Version, "config", cfg)
	for _, msg := range cfg.Deprecations() {
		log.Warn(msg)
	}
	reg := obs.NewRegistry()
	metrics, err := obs.NewMetrics(reg)
	if err != nil {
		return err
	}
	shutdownTracing, err := obs.InitTracing(ctx, obs.TracingOptions{
		Endpoint: cfg.Observability.OTLPEndpoint, SampleRatio: cfg.Observability.TraceSampleRatio, ServiceVersion: bi.Version,
	}, log)
	if err != nil {
		return err
	}
	defer func() {
		if err := shutdownTracing(context.Background()); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("关闭追踪: %w", err))
		}
	}()
	ob, err := outbound.New(outbound.Options{MaxStreamTimeout: cfg.Security.OutboundMaxStreamTimeout,
		Version: bi.Version, Logger: log})
	if err != nil {
		return err
	}
	log.Info("出站流式请求总超时上限（AI 助手的模型调用）", "outbound_max_stream_timeout", cfg.Security.OutboundMaxStreamTimeout.String(),
		"assistant_enabled", cfg.Assistant.Enabled)

	// 后台任务：与信号上下文分离，在 HTTP 服务停止后取消。
	bgParent, bgCancel := context.WithCancel(context.Background())
	defer bgCancel()
	bg, bgCtx := run.WithContext(bgParent)
	env := &serveEnv{
		cfg: cfg, log: log, metrics: metrics, registry: reg, outbound: ob,
		mux: http.NewServeMux(), ready: &readiness{},
		spawn: func(name string, fn func(ctx context.Context) error) { bg.Go(name, fn) },
	}
	stopBackground := func() error {
		bgCancel()
		if err := bg.Wait(); err != nil && !errors.Is(err, context.Canceled) {
			return fmt.Errorf("后台任务: %w", err)
		}
		return nil
	}

	// 第 3–9 步。
	h := d.hooks
	steps := []struct {
		name string
		fn   serveStep
		on   bool
	}{
		{"第 3 步：建立连接池并检查 PG 与平台库版本", h.openDatabase, true},
		{"第 4 步：加载 KEK", h.loadKeys, true},
		{"第 5 步：登记实例", h.registerInstance, true},
		{"第 6 步：加载应用快照", h.loadSnapshots, true},
		{"第 7 步：构建能力注册表", h.buildRegistry, true},
		{"第 8 步：启动 listen 连接", h.startListener, true},
		{"第 9 步：启动 worker", h.startWorkers, cfg.HasRole(config.RoleWorker)},
		{"挂载 API 路由", h.mountRoutes, cfg.HasRole(config.RoleAPI)},
	}
	for _, s := range steps {
		if !s.on {
			continue
		}
		if s.fn == nil {
			log.Debug("启动步骤尚未实现，跳过", "step", s.name)
			continue
		}
		if err := s.fn(ctx, env); err != nil {
			return errors.Join(fmt.Errorf("%s: %w", s.name, err), stopBackground())
		}
	}

	// 第 10 步：开始监听 HTTP 端口。
	env.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	env.mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := env.ready.check(r.Context()); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "reason": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	metricsHandler := obs.MetricsHandler(reg)
	if cfg.Observability.MetricsListen == "" {
		env.mux.Handle("GET /metrics", trustedOnly(cfg.Server.TrustedProxies, metricsHandler))
	}

	servers := []*http.Server{}
	var apiAddr, metricsAddr net.Addr
	httpErr := make(chan error, 2)
	serve := func(name, addr string, handler http.Handler) (net.Addr, error) {
		var lc net.ListenConfig
		ln, err := lc.Listen(ctx, "tcp", addr)
		if err != nil {
			return nil, fmt.Errorf("监听 %s: %w", addr, err)
		}
		srv := newHTTPServer(handler, log)
		servers = append(servers, srv)
		run.Go(ctx, name, func(context.Context) error {
			if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
				return fmt.Errorf("%s: %w", name, err)
			}
			return nil
		}, func(_ string, err error) { httpErr <- err })
		return ln.Addr(), nil
	}
	apiAddr, err = serve("http", cfg.Server.Listen, obs.HTTPMiddleware(log, metrics, env.mux))
	if err != nil {
		return errors.Join(err, stopBackground())
	}
	if cfg.Observability.MetricsListen != "" {
		mm := http.NewServeMux()
		mm.Handle("GET /metrics", metricsHandler)
		metricsAddr, err = serve("metrics", cfg.Observability.MetricsListen, mm)
		if err != nil {
			_ = shutdownServers(servers, time.Second)
			return errors.Join(err, stopBackground())
		}
	}
	env.ready.setReady()
	log.Info("服务已启动", "listen", apiAddr.String(), "roles", strings.Join(cfg.Server.Roles, ","))
	if h.onListening != nil {
		h.onListening(apiAddr, metricsAddr)
	}

	var cause error
	select {
	case <-ctx.Done():
		log.Info("收到退出信号，开始优雅退出", "timeout", cfg.Server.ShutdownTimeout.String())
	case cause = <-httpErr:
		log.Error("HTTP 服务异常退出", "error", cause.Error())
	case <-bgCtx.Done():
		log.Error("后台任务失败，开始退出")
	}

	// 优雅退出：/readyz 先失败，停止接受新请求并等待进行中的请求（最多 shutdown_timeout），
	// 然后取消后台任务（worker 归还未完成的任务）。
	env.ready.setShuttingDown()
	shutdownErr := shutdownServers(servers, cfg.Server.ShutdownTimeout)
	bgErr := stopBackground()
	log.Info("已退出")
	return errors.Join(cause, shutdownErr, bgErr)
}

func shutdownServers(servers []*http.Server, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var errs []error
	for _, s := range servers {
		if err := s.Shutdown(ctx); err != nil {
			_ = s.Close()
			errs = append(errs, fmt.Errorf("优雅退出超时（%s），已强制关闭连接: %w", timeout, err))
		}
	}
	return errors.Join(errs...)
}

// HTTP 连接超时（规格第 15.1 节、ADR-474）。不设整体 ReadTimeout / WriteTimeout：它们会截断 SSE 流式响应与大文件下载；
// 请求体读取按路由限制（bodyReadPolicy），流式写出与下载在每次写出前续期写截止时间。
const (
	httpReadHeaderTimeout = 10 * time.Second
	httpIdleTimeout       = 120 * time.Second
	bodyReadIdle          = 30 * time.Second // 普通请求：两次读到请求体数据之间的最长等待
	bodyReadTotal         = 2 * time.Minute  // 普通请求：读完请求体的总时长上限（/api/call 请求体 ≤ 16 MiB）
	uploadReadIdle        = 60 * time.Second // 上传：只限空闲，不限总时长
)

// newHTTPServer 创建对外 HTTP 服务（API 与独立的 metrics 端口共用）。
func newHTTPServer(handler http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           httpx.BodyReadTimeout(handler, bodyReadPolicy),
		ReadHeaderTimeout: httpReadHeaderTimeout,
		IdleTimeout:       httpIdleTimeout,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// bodyReadPolicy 返回请求体读超时：附件上传（/files/）与工作区文件（/agent/files/）只限空闲，其余请求另限总时长。
func bodyReadPolicy(r *http.Request) (idle, total time.Duration) {
	if strings.HasPrefix(r.URL.Path, "/files/") || strings.HasPrefix(r.URL.Path, "/agent/files/") {
		return uploadReadIdle, 0
	}
	return bodyReadIdle, bodyReadTotal
}

// trustedOnly 只允许来自 trusted_proxies 的请求（按 TCP 对端地址判断，不信任 X-Forwarded-For）。
func trustedOnly(cidrs []string, next http.Handler) http.Handler {
	var prefixes []netip.Prefix
	for _, c := range cidrs {
		if p, err := netip.ParsePrefix(c); err == nil {
			prefixes = append(prefixes, p.Masked())
		} else if a, err := netip.ParseAddr(c); err == nil {
			prefixes = append(prefixes, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ap, err := netip.ParseAddrPort(r.RemoteAddr)
		if err == nil {
			ip := ap.Addr().Unmap()
			for _, p := range prefixes {
				if p.Contains(ip) {
					next.ServeHTTP(w, r)
					return
				}
			}
		}
		http.Error(w, "forbidden", http.StatusForbidden)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	httpx.WriteJSON(w, code, v, httpx.JSONOptions{Charset: true, CacheControl: "no-store"})
}

// instanceName 生成日志中的实例标识（主机名 + 随机后缀）；platform.instance 登记后的 ID 由第 5 步提供。
func instanceName() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "zeokeel"
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	return host + "-" + hex.EncodeToString(b[:])
}

// readiness 汇总 /readyz：启动完成、未处于关闭中、全部检查项通过（第 15.9 节）。
type readiness struct {
	ready    atomic.Bool
	shutting atomic.Bool
	mu       sync.Mutex
	checks   []namedCheck
}

type namedCheck struct {
	name string
	fn   func(ctx context.Context) error
}

// addCheck 增加一个就绪检查项（如数据库可连接、快照已加载、listen 连接正常）。
func (r *readiness) addCheck(name string, fn func(ctx context.Context) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checks = append(r.checks, namedCheck{name, fn})
}

func (r *readiness) setReady()        { r.ready.Store(true) }
func (r *readiness) setShuttingDown() { r.shutting.Store(true) }

func (r *readiness) check(ctx context.Context) error {
	if r.shutting.Load() {
		return errors.New("正在关闭")
	}
	if !r.ready.Load() {
		return errors.New("启动尚未完成")
	}
	r.mu.Lock()
	checks := append([]namedCheck(nil), r.checks...)
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for _, c := range checks {
		if err := c.fn(ctx); err != nil {
			return fmt.Errorf("%s: %w", c.name, err)
		}
	}
	return nil
}
