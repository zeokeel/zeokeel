package registry

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
)

type fakeApps struct {
	states map[string]AppState
	limit  map[string]MCPStage   // clientID → 上限
	grants map[string]GrantLimit // userID|target → 按人授权
	// defaultGrant 是未在 grants 中配置时返回的授权；nil 时返回 write——与平台实现「无匹配授权不收紧」（ADR-198）一致。
	defaultGrant *GrantLimit
	grantErr     error
	err          error
}

func grantKey(userID uuid.UUID, target string) string { return userID.String() + "|" + target }

func (f *fakeApps) GrantLimit(_ context.Context, userID uuid.UUID, target string) (GrantLimit, error) {
	if f.grantErr != nil {
		return GrantLimit{}, f.grantErr
	}
	if g, ok := f.grants[grantKey(userID, target)]; ok {
		return g, nil
	}
	if f.defaultGrant != nil {
		return *f.defaultGrant, nil
	}
	return GrantLimit{Stage: StageWrite}, nil
}

func (f *fakeApps) AppState(_ context.Context, app string) (AppState, error) {
	if f.err != nil {
		return AppState{}, f.err
	}
	st, ok := f.states[app]
	if !ok {
		return AppState{}, contract.Errorf(contract.CodeNotFound, "应用不存在")
	}
	return st, nil
}

func (f *fakeApps) ClientStageLimit(_ context.Context, clientID, _ string) (MCPStage, error) {
	if s, ok := f.limit[clientID]; ok {
		return s, nil
	}
	return StageWrite, nil
}

type fakeDecider struct {
	mu    sync.Mutex
	deny  map[string]bool
	err   error
	calls []string
}

func (f *fakeDecider) CanInvoke(_ context.Context, _ *contract.Principal, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, id)
	if f.err != nil {
		return false, f.err
	}
	return !f.deny[id], nil
}

type fakeLimiter struct {
	deny  bool
	calls int
	class contract.RateClass
}

func (f *fakeLimiter) Allow(_ *contract.Principal, class contract.RateClass) (bool, time.Duration) {
	f.calls++
	f.class = class
	if f.deny {
		return false, 1500 * time.Millisecond
	}
	return true, 0
}

type fakeLog struct {
	mu      sync.Mutex
	entries []CallLogEntry
}

func (f *fakeLog) LogCall(e CallLogEntry) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries = append(f.entries, e)
}

func (f *fakeLog) last(t *testing.T) CallLogEntry {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.entries) == 0 {
		t.Fatal("没有调用日志")
	}
	return f.entries[len(f.entries)-1]
}

type fakeSvc struct{ ids map[uuid.UUID]bool }

func (f *fakeSvc) IsServiceAccount(_ context.Context, id uuid.UUID) (bool, error) {
	return f.ids[id], nil
}

type fakeApprovals struct{ calls []*contract.Call }

func (f *fakeApprovals) StartCapabilityApproval(_ context.Context, call *contract.Call) (*contract.Result, error) {
	f.calls = append(f.calls, call)
	return &contract.Result{Value: map[string]any{"status": "pending_approval", "approvalInstanceId": "ai1"}}, nil
}

// fakeStore 是内存中的确认存储。
type fakeStore struct {
	mu    sync.Mutex
	confs map[uuid.UUID]*PendingConfirmation
	idem  map[string]*IdempotencyRow
	// onInsert 可在插入前模拟并发请求写入的行（返回非 nil 表示已有行）。
	onInsert func(row IdempotencyRow) *IdempotencyRow
	creates  int
	deletes  int
	expired  []uuid.UUID
}

func newFakeStore() *fakeStore {
	return &fakeStore{confs: map[uuid.UUID]*PendingConfirmation{}, idem: map[string]*IdempotencyRow{}}
}

func idemKey(app string, k IdempotencyKey) string {
	return app + "|" + k.PrincipalID.String() + "|" + k.ClientID + "|" + k.CapabilityID + "|" + k.Key
}

func (f *fakeStore) CreateConfirmation(_ context.Context, c *PendingConfirmation) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *c
	f.confs[c.ID] = &cp
	f.creates++
	return nil
}

func (f *fakeStore) GetConfirmation(_ context.Context, id uuid.UUID) (*PendingConfirmation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.confs[id]
	if !ok {
		return nil, nil
	}
	cp := *c
	return &cp, nil
}

func (f *fakeStore) ExpireConfirmation(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.confs[id]; ok && c.Status == ConfirmationPending {
		c.Status = ConfirmationExpired
	}
	f.expired = append(f.expired, id)
	return nil
}

func (f *fakeStore) GetIdempotency(_ context.Context, app string, k IdempotencyKey) (*IdempotencyRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.idem[idemKey(app, k)]
	if !ok {
		return nil, nil
	}
	cp := *r
	return &cp, nil
}

func (f *fakeStore) InsertConfirmingIdempotency(_ context.Context, app string, row IdempotencyRow) (*IdempotencyRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.onInsert != nil {
		if ex := f.onInsert(row); ex != nil {
			f.onInsert = nil
			f.idem[idemKey(app, row.IdempotencyKey)] = ex
		}
	}
	if r, ok := f.idem[idemKey(app, row.IdempotencyKey)]; ok {
		cp := *r
		return &cp, nil
	}
	cp := row
	f.idem[idemKey(app, row.IdempotencyKey)] = &cp
	return nil, nil
}

func (f *fakeStore) DeleteIdempotency(_ context.Context, app string, k IdempotencyKey, cid uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := idemKey(app, k)
	if r, ok := f.idem[key]; ok && r.Status == IdempotencyConfirming && r.ConfirmationID != nil && *r.ConfirmationID == cid {
		delete(f.idem, key)
		f.deletes++
	}
	return nil
}

func (f *fakeStore) setConfStatus(id uuid.UUID, st ConfirmationStatus, result string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confs[id].Status = st
	if result != "" {
		f.confs[id].Result = json.RawMessage(result)
	}
}

// env 是测试用的注册表与全部假依赖。
type env struct {
	reg       *Registry
	apps      *fakeApps
	decider   *fakeDecider
	limiter   *fakeLimiter
	store     *fakeStore
	log       *fakeLog
	svc       *fakeSvc
	approvals *fakeApprovals
	now       time.Time
	handled   []*contract.Call
	risk      *fakeRisk
}

var (
	userA = uuid.MustParse("01900000-0000-7000-8000-00000000000a")
	userB = uuid.MustParse("01900000-0000-7000-8000-00000000000b")
)

func uiP() *contract.Principal {
	return &contract.Principal{UserID: userA, ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}
}

func mcpP(scopes ...string) *contract.Principal {
	return &contract.Principal{UserID: userA, ClientID: "https://agent.example/cimd", Channel: contract.ChannelMCP, Scopes: scopes}
}

func wfP(user uuid.UUID, app string) *contract.Principal {
	return &contract.Principal{UserID: user, ClientID: "workflow:wf_1", Channel: contract.ChannelWorkflow, App: app}
}

func newEnv(t *testing.T, platform []contract.CapabilitySpec, apps ...AppCapabilities) *env {
	t.Helper()
	e := &env{
		apps:      &fakeApps{states: map[string]AppState{}, limit: map[string]MCPStage{}, grants: map[string]GrantLimit{}},
		decider:   &fakeDecider{deny: map[string]bool{}},
		limiter:   &fakeLimiter{},
		store:     newFakeStore(),
		log:       &fakeLog{},
		svc:       &fakeSvc{ids: map[uuid.UUID]bool{}},
		approvals: &fakeApprovals{},
		risk:      &fakeRisk{risks: map[string]contract.Risk{}},
		now:       time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC),
	}
	wrap := func(s contract.CapabilitySpec) contract.CapabilitySpec {
		h := s.Handler
		s.Handler = func(ctx context.Context, call *contract.Call) (*contract.Result, error) {
			e.handled = append(e.handled, call)
			return h(ctx, call)
		}
		return s
	}
	for i := range platform {
		platform[i] = wrap(platform[i])
	}
	reg, err := New(Deps{
		Apps: e.apps, Decider: e.decider, Limiter: e.limiter, Confirmations: e.store,
		CallLog: e.log, ServiceAccounts: e.svc, Approvals: e.approvals, Risk: e.risk,
		Now: func() time.Time { return e.now },
	}, Options{PublicURL: "https://paas.example.com", APIGroup: "paas.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.SetPlatform(platform); err != nil {
		t.Fatal(err)
	}
	for _, ac := range apps {
		for i := range ac.Specs {
			ac.Specs[i] = wrap(ac.Specs[i])
		}
		e.apps.states[ac.App] = AppState{Status: AppStatusActive, MCPStage: StageWrite, TestEnvStatus: "ready", TestMCPStage: StageWrite}
		if err := reg.PutApp(ac); err != nil {
			t.Fatal(err)
		}
	}
	e.reg = reg
	return e
}

func errCode(t *testing.T, err error) contract.Code {
	t.Helper()
	if err == nil {
		t.Fatal("应当返回错误")
	}
	ce, ok := err.(*contract.Error)
	if !ok {
		t.Fatalf("错误必须是 *contract.Error：%T %v", err, err)
	}
	return ce.Code
}

func wantCode(t *testing.T, err error, code contract.Code) *contract.Error {
	t.Helper()
	if got := errCode(t, err); got != code {
		t.Fatalf("got %s (%v) want %s", got, err, code)
	}
	return err.(*contract.Error)
}

// fakeRisk 模拟 schema 的 RiskReporter：按能力 ID 返回实际风险。
type fakeRisk struct {
	risks map[string]contract.Risk
	err   error
}

func (f *fakeRisk) EffectiveRisk(_ context.Context, call *contract.Call) (contract.Risk, error) {
	return f.risks[call.CapabilityID], f.err
}
