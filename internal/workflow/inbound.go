package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	_ "embed"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/time/rate"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/expr"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
)

// 入站接口（ADR-081、082，第 11.10 节）。HTTP 入口在 httpapi 的 External（/hooks/{app}/{name}[/test]），
// 经 cmd/zeokeel 的适配器调用：
//
//	func (e *Engine) ReceiveInbound(ctx context.Context, env contract.Env, app, name string, r InboundRequest) (InboundResult, error)
//
// 公开表单（ADR-086，第 11.11 节）的入口在 public.go：PublicFormInfo、PublicCode、PublicUpload、PublicSubmit、PublicStatus。
// 错误为 *contract.Error；InboundResult 带 HTTP 状态与响应体。

//go:embed inbound.sql
var inboundSQL string

var iq = sqlfile.Parse(inboundSQL)

func isql(name string, n store.AppNames) string {
	return strings.ReplaceAll(iq.Q(name), "{{sys}}", n.SysSchema)
}

// inbound_log.kind。
const (
	logKindInbound    = "inbound"
	logKindPublicForm = "public_form"
)

// inbound_log.outcome。
const (
	outcomeAccepted  = "accepted"
	outcomeIgnored   = "ignored"
	outcomeDuplicate = "duplicate"
	outcomeRejected  = "rejected"
	outcomeFailed    = "failed"
)

// InboundRequest 是一次入站请求（httpapi.InboundRequest 的同构类型）。
type InboundRequest struct {
	Method, ContentType, RemoteIP string
	Headers                       map[string]string // 小写键
	Query                         map[string]string
	Body                          []byte
}

// InboundResult 是入站请求的响应。
type InboundResult struct {
	Status int
	Body   any
}

// ServiceUsers 解析服务账号用户名（runAs，ADR-081 第 3 条）；Directory 实现它时 runAs 可以写服务账号，
// 否则只支持 system。用户不存在、不是服务账号或已停用时返回 ok = false。
type ServiceUsers interface {
	ServiceUserByName(ctx context.Context, name string) (id uuid.UUID, ok bool, err error)
}

// externalState 是入站与公开表单的进程内状态：按端点的令牌桶、失败日志节流、按 IP / 邮箱的小时计数与验证码失败次数。
// 多实例部署时各实例分别计数（ADR-086 后果）。
type externalState struct {
	mu       sync.Mutex
	buckets  map[string]*rate.Limiter
	logGate  map[string]time.Time
	windows  map[string]*hourWindow
	codeFail map[string]int
}

type hourWindow struct {
	start time.Time
	n     int
}

const maxExternalEntries = 20000

func (s *externalState) init() {
	if s.buckets == nil {
		s.buckets, s.logGate, s.windows, s.codeFail = map[string]*rate.Limiter{}, map[string]time.Time{}, map[string]*hourWindow{}, map[string]int{}
	}
}

// allow 按端点限流（每分钟 perMinute 次，突发同值）。
func (s *externalState) allow(key string, perMinute int, now time.Time) (bool, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.init()
	lim := s.buckets[key]
	if lim == nil || lim.Burst() != perMinute {
		if len(s.buckets) > maxExternalEntries {
			clear(s.buckets)
		}
		lim = rate.NewLimiter(rate.Limit(float64(perMinute)/60), perMinute)
		s.buckets[key] = lim
	}
	r := lim.ReserveN(now, 1)
	if d := r.DelayFrom(now); d > 0 {
		r.CancelAt(now)
		return false, d
	}
	return true, 0
}

// gate 报告失败日志是否可以写（每个键每秒最多 1 条，ADR-081 第 5 条）。
func (s *externalState) gate(key string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.init()
	if last, ok := s.logGate[key]; ok && now.Sub(last) < time.Second {
		return false
	}
	if len(s.logGate) > maxExternalEntries {
		clear(s.logGate)
	}
	s.logGate[key] = now
	return true
}

// hit 在一小时窗口内计数：未超过 limit 时加一并返回 true。
func (s *externalState) hit(key string, limit int, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.init()
	w := s.windows[key]
	if w == nil || now.Sub(w.start) >= time.Hour {
		if len(s.windows) > maxExternalEntries {
			for k, v := range s.windows {
				if now.Sub(v.start) >= time.Hour {
					delete(s.windows, k)
				}
			}
		}
		w = &hourWindow{start: now}
		s.windows[key] = w
	}
	if w.n >= limit {
		return false
	}
	w.n++
	return true
}

// fail 记一次验证码错误，返回累计次数。
func (s *externalState) fail(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.init()
	if len(s.codeFail) > maxExternalEntries {
		clear(s.codeFail)
	}
	s.codeFail[key]++
	return s.codeFail[key]
}

// logEntry 是 inbound_log 的一行。
type logEntry struct {
	kind, id, name string
	status         int
	outcome        string
	ip             string
	dedupe         string
	eventID        *uuid.UUID
	recordID       *uuid.UUID
	err            string
	started        time.Time
}

// writeLog 写入 inbound_log；失败只记录日志，不影响响应。
func (e *Engine) writeLog(ctx context.Context, ref string, l logEntry) {
	now := e.d.Now()
	ip := any(nil)
	if l.ip != "" {
		ip = l.ip
	}
	ded := any(nil)
	if l.dedupe != "" {
		ded = l.dedupe
	}
	msg := any(nil)
	if l.err != "" {
		msg = truncateRunes(l.err, 500)
	}
	err := appTx(context.WithoutCancel(ctx), e.d.DB, ref, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		_, err := tx.Exec(ctx, isql("inbound_log_insert", n), uuid.Must(uuid.NewV7()), l.kind, l.id, l.name, now, l.status, l.outcome,
			ip, ded, l.eventID, l.recordID, msg, int(now.Sub(l.started).Milliseconds()))
		return err
	})
	if err != nil {
		e.d.Logger.Error("写入入站日志失败", "app", ref, "name", l.name, "err", err)
	}
}

// statusOf 返回错误对应的 HTTP 状态。
func statusOf(err error) int {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce.Code.HTTPStatus()
	}
	return http.StatusInternalServerError
}

// errText 返回写入日志的错误摘要。
func errText(err error) string {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return string(ce.Code) + ": " + ce.Message
	}
	return err.Error()
}

// runAsPrincipal 解析 runAs（system 或服务账号用户名）并构造执行身份。
func (e *Engine) runAsPrincipal(ctx context.Context, ref, runAs, clientID string) (*contract.Principal, error) {
	key, env := store.SplitAppRef(ref)
	p := &contract.Principal{UserID: contract.SystemUserID, ClientID: clientID, Channel: contract.ChannelWorkflow, App: key, Env: env}
	if runAs == "" || runAs == RunAsSystem {
		return p, nil
	}
	su, ok := e.d.Directory.(ServiceUsers)
	if !ok {
		return nil, contract.Errorf(contract.CodeUnavailable, "执行身份不可用")
	}
	id, found, err := su.ServiceUserByName(ctx, runAs)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, contract.Errorf(contract.CodeUnavailable, "执行身份不可用：服务账号 %s 不存在或已停用", runAs)
	}
	p.UserID = id
	return p, nil
}

// evalCEL 求值入站或公开表单的表达式；求值错误映射为 422。
func (e *Engine) evalCEL(ctx context.Context, p *expr.Program, what string, request, result any) (any, error) {
	v, err := p.Eval(ctx, expr.Activation{Now: e.d.Now(), User: &expr.User{ID: contract.SystemUserID.String()},
		Vars: map[string]any{"request": request, "result": result}})
	if err != nil {
		return nil, contract.Errorf(contract.CodeValidationFailed, "%s 求值失败：%v", what, err)
	}
	return v, nil
}

// inboundDedupeKey 是幂等键 hex(sha256("inbound:" ‖ 稳定 ID ‖ ":" ‖ 值))（ADR-081 第 4 条）。
func inboundDedupeKey(id, value string) string {
	sum := sha256.Sum256([]byte("inbound:" + id + ":" + value))
	return hex.EncodeToString(sum[:])
}

// inboundEventNS 是 emit 模式事件 ID（UUIDv5）的命名空间。
var inboundEventNS = uuid.MustParse("6f1c2a52-7f0e-5b2c-9a51-3a0d6c1e4b70")

// parseInboundBody 按 accept 解析请求体，返回 request.body（email 时为 nil，另返回 request.email）。
func parseInboundBody(accept, contentType string, body []byte) (any, map[string]any, error) {
	switch accept {
	case "email":
		m, err := parseInboundEmail(body)
		if err != nil {
			return nil, nil, contract.Errorf(contract.CodeInvalidInput, "%v", err)
		}
		return nil, m.toMap(), nil
	case "form":
		q, err := url.ParseQuery(string(body))
		if err != nil {
			return nil, nil, contract.Errorf(contract.CodeInvalidInput, "请求体不是有效的表单格式")
		}
		m := map[string]any{}
		for k, v := range q {
			if len(v) > 0 {
				m[k] = v[0]
			}
		}
		return m, nil, nil
	case "text":
		if !utf8.Valid(body) {
			return nil, nil, contract.Errorf(contract.CodeInvalidInput, "请求体不是 UTF-8 文本")
		}
		return string(body), nil, nil
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		return map[string]any{}, nil, nil
	}
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, nil, contract.Errorf(contract.CodeInvalidInput, "请求体不是有效的 JSON")
	}
	return v, nil, nil
}

// ReceiveInbound 处理一次入站请求（ADR-081 第 3 条）：限流 → IP 白名单 → 请求体上限 → 鉴权 → 解析 → when → 去重 →
// call 或 emit，并写 inbound_log。env 为测试环境时使用测试版的定义与数据（/hooks/{app}/{name}/test）。
func (e *Engine) ReceiveInbound(ctx context.Context, env contract.Env, app, name string, r InboundRequest) (InboundResult, error) {
	ref := store.AppRef(app, env)
	if _, err := store.AppNamesFor(ref); err != nil {
		return InboundResult{}, contract.Errorf(contract.CodeNotFound, "入站接口不存在")
	}
	defs, err := e.d.Defs.Current(ctx, ref)
	if err != nil {
		if errors.Is(err, ErrNotPublished) || isMissingApp(err) {
			return InboundResult{}, contract.Errorf(contract.CodeNotFound, "入站接口不存在")
		}
		return InboundResult{}, err
	}
	def := defs.Inbounds[name]
	if def == nil || !def.Enabled {
		return InboundResult{}, contract.Errorf(contract.CodeNotFound, "入站接口不存在或已停用")
	}
	now := e.d.Now()
	l := logEntry{kind: logKindInbound, id: def.ID, name: def.Name, ip: r.RemoteIP, started: now}
	gateKey := ref + "/" + def.Name
	reject := func(err error) (InboundResult, error) {
		if e.ext.gate(gateKey, now) {
			l.status, l.outcome, l.err = statusOf(err), outcomeRejected, errText(err)
			e.writeLog(ctx, ref, l)
		}
		return InboundResult{}, err
	}
	if ok, wait := e.ext.allow(gateKey, def.RateLimit, now); !ok {
		ce := contract.Errorf(contract.CodeRateLimited, "请求过于频繁，请稍后再试")
		ce.Retryable, ce.RetryAfterMs = true, max(wait.Milliseconds(), 1)
		return reject(ce)
	}
	if !inboundIPAllowed(def.IPAllowlist, r.RemoteIP) {
		return reject(contract.Errorf(contract.CodeForbidden, "来源地址不在允许范围内"))
	}
	if len(r.Body) > def.MaxBodyBytes {
		ce := contract.Errorf(contract.CodeInvalidInput, "请求体超过 %d 字节", def.MaxBodyBytes)
		if e.ext.gate(gateKey, now) {
			l.status, l.outcome, l.err = http.StatusRequestEntityTooLarge, outcomeRejected, errText(ce)
			e.writeLog(ctx, ref, l)
		}
		return InboundResult{Status: http.StatusRequestEntityTooLarge, Body: ce}, nil
	}
	secret, err := e.inboundSecret(ctx, ref, def.Auth.SecretRef)
	if err != nil {
		return reject(err)
	}
	if err := verifyInboundAuth(def.Auth, secret, r.Headers, r.Query, r.Body, now); err != nil {
		return reject(err)
	}
	// 以下为已通过鉴权的请求：每次都写日志。
	fail := func(err error) (InboundResult, error) {
		l.status, l.outcome, l.err = statusOf(err), outcomeFailed, errText(err)
		e.writeLog(ctx, ref, l)
		return InboundResult{}, err
	}
	body, email, err := parseInboundBody(def.Accept, r.ContentType, r.Body)
	if err != nil {
		return fail(err)
	}
	headers := map[string]any{}
	for k, v := range r.Headers {
		headers[k] = v
	}
	query := map[string]any{}
	for k, v := range r.Query {
		query[k] = v
	}
	request := map[string]any{"method": r.Method, "headers": headers, "query": query, "remoteIp": r.RemoteIP}
	if email != nil {
		request["email"] = email
	} else {
		request["body"] = body
	}
	if def.when != nil {
		v, err := e.evalCEL(ctx, def.when, "when", request, nil)
		if err != nil {
			return fail(err)
		}
		if ok, _ := v.(bool); !ok {
			l.status, l.outcome = http.StatusAccepted, outcomeIgnored
			e.writeLog(ctx, ref, l)
			return InboundResult{Status: http.StatusAccepted, Body: map[string]any{"ignored": true}}, nil
		}
	}
	if def.dedupe != nil {
		v, err := e.evalCEL(ctx, def.dedupe, "dedupe", request, nil)
		if err != nil {
			return fail(err)
		}
		if s := fmt.Sprint(v); v != nil && s != "" {
			l.dedupe = inboundDedupeKey(def.ID, s)
		}
	}
	p, err := e.runAsPrincipal(ctx, ref, def.RunAs, "inbound:"+def.ID)
	if err != nil {
		return fail(err)
	}
	if def.Mode() == "emit" {
		return e.inboundEmit(ctx, ref, def, request, l)
	}
	args := map[string]any{}
	if def.args != nil {
		v, err := e.evalCEL(ctx, def.args, "call.args", request, nil)
		if err != nil {
			return fail(err)
		}
		m, ok := v.(map[string]any)
		if !ok {
			return fail(contract.Errorf(contract.CodeValidationFailed, "call.args 的结果必须是对象"))
		}
		args = m
	}
	key := l.dedupe
	if key == "" {
		key = uuid.Must(uuid.NewV7()).String()
	}
	res, err := e.invokeForFlow(ctx, p, def.Capability, args, key)
	if err != nil {
		return fail(err)
	}
	var out any = map[string]any{"ok": true}
	if def.respBody != nil {
		if out, err = e.evalCEL(ctx, def.respBody, "response.body", request, res); err != nil {
			return fail(err)
		}
	}
	if m, ok := res.(map[string]any); ok {
		if id, err := uuid.Parse(fmt.Sprint(m["id"])); err == nil {
			l.recordID = &id
		}
	}
	l.status, l.outcome = http.StatusOK, outcomeAccepted
	e.writeLog(ctx, ref, l)
	return InboundResult{Status: http.StatusOK, Body: out}, nil
}

// inboundEmit 写入 outbox 事件 <反转组名>.inbound.received（ADR-081 第 3 条 emit 模式）。
func (e *Engine) inboundEmit(ctx context.Context, ref string, def *InboundDef, request map[string]any, l logEntry) (InboundResult, error) {
	key := appKey(ref)
	now := e.d.Now()
	ev, err := NewEvent(e.d.DeploymentID, ref, e.prefix+".inbound.received", key+"/"+def.Name,
		map[string]any{"inbound": def.Name, "request": request, "receivedAt": now.UTC().Format(time.RFC3339Nano)}, now)
	if err != nil {
		return InboundResult{}, err
	}
	if l.dedupe != "" {
		ev.ID = uuid.NewSHA1(inboundEventNS, []byte(l.dedupe)).String()
	}
	err = appTx(ctx, e.d.DB, ref, false, func(ctx context.Context, tx pgx.Tx, _ store.AppNames) error {
		return WriteOutbox(ctx, tx, ref, ev)
	})
	id := uuid.MustParse(ev.ID)
	l.eventID = &id
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == pgerrcode.UniqueViolation {
		l.status, l.outcome = http.StatusOK, outcomeDuplicate
		e.writeLog(ctx, ref, l)
		return InboundResult{Status: http.StatusOK, Body: map[string]any{"duplicate": true, "eventId": ev.ID}}, nil
	}
	if err != nil {
		l.status, l.outcome, l.err = http.StatusInternalServerError, outcomeFailed, err.Error()
		e.writeLog(ctx, ref, l)
		return InboundResult{}, err
	}
	l.status, l.outcome = http.StatusAccepted, outcomeAccepted
	e.writeLog(ctx, ref, l)
	return InboundResult{Status: http.StatusAccepted, Body: map[string]any{"eventId": ev.ID}}, nil
}

// inboundSecret 读取入站接口的密钥；测试环境中未单独设置时使用正式版的同名密钥（第三方通常只配置一个密钥）。
func (e *Engine) inboundSecret(ctx context.Context, ref, name string) ([]byte, error) {
	v, err := e.readSecret(ctx, ref, name)
	var ce *contract.Error
	if err != nil && errors.As(err, &ce) && ce.Code == contract.CodeNotFound && appEnv(ref).IsTest() {
		v, err = e.readSecret(ctx, appKey(ref), name)
	}
	if err != nil {
		if errors.As(err, &ce) && ce.Code == contract.CodeNotFound {
			return nil, contract.Errorf(contract.CodeUnavailable, "入站接口的密钥 %s 未设置", name)
		}
		return nil, err
	}
	return v, nil
}

// isMissingApp 报告错误是否表示应用（或测试环境）的系统表不存在。
func isMissingApp(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == pgerrcode.UndefinedTable || pe.Code == pgerrcode.InvalidSchemaName)
}

// CleanInboundLog 删除 30 天前的入站日志（每日系统任务 inbound_log_cleanup，ADR-081 第 5 条）；
// 应用列表含已创建测试环境的 "<key>@test"。
func (e *Engine) CleanInboundLog(ctx context.Context) error {
	apps, err := e.ActiveApps(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, ref := range apps {
		err := appTx(ctx, e.d.DB, ref, false, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
			_, err := tx.Exec(ctx, isql("inbound_log_purge", n))
			return err
		})
		if err != nil && !isMissingApp(err) {
			e.d.Logger.Error("清理入站日志失败", "app", ref, "err", err)
			errs = append(errs, fmt.Errorf("%s: %w", ref, err))
		}
	}
	return errors.Join(errs...)
}
