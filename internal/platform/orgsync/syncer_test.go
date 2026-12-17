package orgsync_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/platform/orgsync"
)

type fakeCreds struct {
	cred platform.IdPCredentials
	err  error
	got  uuid.UUID
}

func (f *fakeCreds) Credentials(_ context.Context, id uuid.UUID) (platform.IdPCredentials, error) {
	f.got = id
	return f.cred, f.err
}

type fakeSource struct {
	provider string
	dir      *platform.Directory
	err      error
}

func (f *fakeSource) Provider() string { return f.provider }
func (f *fakeSource) Fetch(context.Context, platform.IdPCredentials) (*platform.Directory, error) {
	return f.dir, f.err
}

func TestSyncerHandleJob(t *testing.T) {
	m := newMem()
	creds := &fakeCreds{cred: wecomCred()}
	t0 := time.Date(2026, 12, 11, 2, 0, 0, 0, time.UTC)
	tick := t0
	s := &orgsync.Syncer{
		Sources: []platform.DirectorySource{&fakeSource{provider: platform.SyncProviderWeCom, dir: sampleDir()}},
		Creds:   creds, Writer: m,
		Now: func() time.Time { tick = tick.Add(time.Second); return tick },
	}
	out, err := s.HandleJob(context.Background(), json.RawMessage(`{"idpId":"`+idp.String()+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	if creds.got != idp {
		t.Error("按 payload 中的 idpId 读取凭据")
	}
	var r platform.SyncReport
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatal(err)
	}
	if r.UsersCreated != 2 || !r.StartedAt.Equal(t0.Add(time.Second)) || !r.FinishedAt.After(r.StartedAt) {
		t.Errorf("report = %+v", r)
	}
}

func TestSyncerErrors(t *testing.T) {
	ctx := context.Background()
	mk := func(cred platform.IdPCredentials, credErr error, src *fakeSource) *orgsync.Syncer {
		return &orgsync.Syncer{Sources: []platform.DirectorySource{src}, Creds: &fakeCreds{cred: cred, err: credErr}, Writer: newMem()}
	}
	ok := &fakeSource{provider: platform.SyncProviderWeCom, dir: sampleDir()}
	if _, err := mk(wecomCred(), nil, ok).HandleJob(ctx, json.RawMessage(`{`)); err == nil {
		t.Error("payload 无效")
	}
	boom := errors.New("boom")
	if _, err := mk(wecomCred(), boom, ok).Sync(ctx, idp); !errors.Is(err, boom) {
		t.Error("凭据错误")
	}
	disabled := wecomCred()
	disabled.Sync.Enabled = false
	if _, err := mk(disabled, nil, ok).Sync(ctx, idp); err == nil {
		t.Error("未启用同步")
	}
	ding := dingCred()
	if _, err := mk(ding, nil, ok).Sync(ctx, idp); err == nil {
		t.Error("没有对应提供方的适配器")
	}
	if _, err := mk(wecomCred(), nil, &fakeSource{provider: platform.SyncProviderWeCom, err: boom}).Sync(ctx, idp); !errors.Is(err, boom) {
		t.Error("Fetch 错误")
	}
	if _, err := mk(wecomCred(), nil, &fakeSource{provider: platform.SyncProviderWeCom, dir: &platform.Directory{}}).Sync(ctx, idp); err == nil {
		t.Error("空目录")
	}
}

// 端到端：伪造的企业微信 API → 适配器 → 写入。
func TestSyncerWeComEndToEnd(t *testing.T) {
	mux, _ := wecomServer(t, defaultWeComUsers())
	srv, c := fakeAPI(t, mux)
	m := newMem()
	s := &orgsync.Syncer{Sources: []platform.DirectorySource{&orgsync.WeCom{Client: c, BaseURL: srv.URL}},
		Creds: &fakeCreds{cred: wecomCred()}, Writer: m}
	r, err := s.Sync(context.Background(), idp)
	if err != nil {
		t.Fatal(err)
	}
	if r.DepartmentsCreated != 3 || r.UsersCreated != 2 || len(r.Errors) != 0 {
		t.Fatalf("report = %+v", r)
	}
	if u := m.userBySub("lisi"); u == nil || u.ManagerID == nil || *u.ManagerID != m.userBySub("ZhangSan").ID {
		t.Fatal("直属上级")
	}
}

type fakeDepartures struct {
	got        []platform.DepartedUser
	handoverTo string
	err        error
}

func (f *fakeDepartures) Departed(_ context.Context, _ uuid.UUID, us []platform.DepartedUser, handoverTo string) ([]platform.DepartedUser, error) {
	f.got, f.handoverTo = us, handoverTo
	if f.err != nil {
		return nil, f.err
	}
	out := slices.Clone(us)
	for i := range out {
		if out[i].ManagerID != nil && handoverTo == platform.HandoverToManager {
			h := uuid.New()
			out[i].HandoverID = &h
		}
	}
	return out, nil
}

// ADR-076：同步检测到离职（外部停用或消失）时，把离职人员与其上级交给 Departures；报告列出并带交接 ID。
func TestSyncerDeparted(t *testing.T) {
	ctx := context.Background()
	m := newMem()
	cred := wecomCred()
	cred.Sync.HandoverTo = platform.HandoverToManager
	src := &fakeSource{provider: platform.SyncProviderWeCom, dir: sampleDir()}
	dep := &fakeDepartures{}
	s := &orgsync.Syncer{Sources: []platform.DirectorySource{src}, Creds: &fakeCreds{cred: cred}, Writer: m, Departures: dep}
	if _, err := s.Sync(ctx, idp); err != nil {
		t.Fatal(err)
	}
	if dep.got != nil {
		t.Fatalf("首次同步没有离职人员，不应调用: %+v", dep.got)
	}
	// 李四离职（外部停用）
	d := sampleDir()
	d.Users[1].Active = false
	src.dir = d
	r, err := s.Sync(ctx, idp)
	if err != nil {
		t.Fatal(err)
	}
	ls, zs := m.userBySub("ls"), m.userBySub("zs")
	if len(dep.got) != 1 || dep.got[0].UserID != ls.ID || dep.got[0].ManagerID == nil || *dep.got[0].ManagerID != zs.ID ||
		dep.got[0].Username != "lisi" || dep.handoverTo != platform.HandoverToManager {
		t.Fatalf("Departed 参数 %+v / %q", dep.got, dep.handoverTo)
	}
	if len(r.Departed) != 1 || r.Departed[0].HandoverID == nil {
		t.Fatalf("报告 %+v", r.Departed)
	}
	// Departures 失败只记入报告，不使同步失败
	d2 := sampleDir()
	d2.Users = d2.Users[1:2]
	src.dir = d2
	ls.Active = true
	dep.err = errors.New("队列不可用")
	r, err = s.Sync(ctx, idp)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Errors) == 0 || len(r.Departed) != 1 || r.Departed[0].UserID != zs.ID {
		t.Fatalf("报告 %+v", r)
	}
}

// ADR-070：managerFrom = deptLeader 时，外部未给出上级的人员取主部门负责人（本人即负责人时取上级部门负责人）。
func TestSyncerManagerFromDeptLeader(t *testing.T) {
	m := newMem()
	cred := wecomCred()
	cred.Sync.ManagerFrom = platform.ManagerFromDeptLeader
	d := sampleDir()
	d.Departments[1].LeaderSub = "boss" // 总部负责人
	d.Users[1].ManagerSub = ""          // 李四在测试组（无负责人）→ 研发部负责人张三
	d.Users = append(d.Users, platform.DirectoryUser{Subject: "boss", Username: "boss", DisplayName: "老板", Active: true,
		Departments: []platform.DirectoryMembership{{Code: "wecom:1", Primary: true}}})
	s := &orgsync.Syncer{Sources: []platform.DirectorySource{&fakeSource{provider: platform.SyncProviderWeCom, dir: d}},
		Creds: &fakeCreds{cred: cred}, Writer: m}
	if _, err := s.Sync(context.Background(), idp); err != nil {
		t.Fatal(err)
	}
	zs, ls, boss := m.userBySub("zs"), m.userBySub("ls"), m.userBySub("boss")
	if ls.ManagerID == nil || *ls.ManagerID != zs.ID {
		t.Fatal("李四的上级应为研发部负责人张三")
	}
	if zs.ManagerID == nil || *zs.ManagerID != boss.ID {
		t.Fatal("张三是研发部负责人，上级应为总部负责人")
	}
	if boss.ManagerID != nil {
		t.Fatal("总部负责人没有上级")
	}
}

// Writer 同时实现 Departures 时（PlatformStore）自动使用。
type memWithDepartures struct {
	*memWriter
	fakeDepartures
}

func TestSyncerDeparturesFromWriter(t *testing.T) {
	m := &memWithDepartures{memWriter: newMem()}
	src := &fakeSource{provider: platform.SyncProviderWeCom, dir: sampleDir()}
	s := &orgsync.Syncer{Sources: []platform.DirectorySource{src}, Creds: &fakeCreds{cred: wecomCred()}, Writer: m}
	if _, err := s.Sync(context.Background(), idp); err != nil {
		t.Fatal(err)
	}
	d := sampleDir()
	d.Users[0].Active = false
	src.dir = d
	if _, err := s.Sync(context.Background(), idp); err != nil {
		t.Fatal(err)
	}
	if len(m.got) != 1 || m.handoverTo != "" {
		t.Fatalf("Departed %+v", m.got)
	}
}
