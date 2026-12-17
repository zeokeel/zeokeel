package testenv_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/testenv"
	"github.com/zeokeel/zeokeel/internal/store"
)

func (f *fixture) payloads(t *testing.T, kind string) []testenv.SeedPayload {
	t.Helper()
	var out []testenv.SeedPayload
	err := store.InTx(context.Background(), f.env.Runtime, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT payload FROM platform.job WHERE app_key = $1 AND kind = $2 ORDER BY created_at`, f.key, kind)
		if err != nil {
			return err
		}
		raws, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
		for _, b := range raws {
			p, err := testenv.ParseSeedPayload(b)
			if err != nil {
				return err
			}
			out = append(out, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// <app>.testenv.seed（第 6.20.5、6.20.9 节）：测试环境不存在时 conflict；否则入队 testenv.seed 任务，参数随任务传递；
// 排队中重复调用返回同一任务。reset {seed: true} 在重建后经 Deps.Seed 入队示例数据任务。
func TestSeedCapability(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	var spec contract.CapabilitySpec
	for _, s := range f.mgr.Specs(f.key) {
		if s.ID == f.key+".testenv.seed" {
			spec = s
		}
	}
	if spec.Handler == nil {
		t.Fatal("缺少能力 testenv.seed")
	}
	if spec.Kind != contract.KindJob || spec.Risk != contract.RiskLow || spec.Confirm != contract.ConfirmNone {
		t.Fatalf("%+v", spec)
	}
	call := func(args string) (*contract.Result, error) {
		return spec.Handler(ctx, &contract.Call{CapabilityID: spec.ID, Args: json.RawMessage(args),
			Principal: &contract.Principal{UserID: f.creator, Channel: contract.ChannelUI}})
	}
	if _, err := call(`{}`); !isCode(err, contract.CodeConflict) {
		t.Fatalf("测试环境尚未创建：%v", err)
	}
	if _, err := f.mgr.Provision(ctx, f.key, f.creator); err != nil {
		t.Fatal(err)
	}
	if _, err := call(`{"perObject":0}`); !isCode(err, contract.CodeInvalidInput) {
		t.Fatalf("perObject 超出 1–200：%v", err)
	}
	r, err := call(`{"objects":["customer"],"perObject":5,"runAutomations":true}`)
	if err != nil {
		t.Fatal(err)
	}
	ref := r.Value.(testenv.JobRef)
	r2, err := call(`{}`)
	if err != nil || r2.Value.(testenv.JobRef).JobID != ref.JobID {
		t.Fatalf("排队中重复调用应返回同一任务：%+v %v", r2, err)
	}
	ps := f.payloads(t, testenv.KindSeed)
	want := testenv.SeedPayload{App: f.key, CreatedBy: f.creator, Objects: []string{"customer"}, PerObject: 5, RunAutomations: true}
	if len(ps) != 1 || ps[0].App != want.App || ps[0].CreatedBy != want.CreatedBy || ps[0].PerObject != 5 || !ps[0].RunAutomations ||
		len(ps[0].Objects) != 1 || ps[0].Objects[0] != "customer" {
		t.Fatalf("%+v", ps)
	}
	if got := f.jobs(t, testenv.KindSeed); len(got) != 1 || got[0] != "queued prod testenv.seed:"+f.key+" false" {
		t.Fatalf("%q", got)
	}
}

func TestResetWithSeed(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	var mgr *testenv.Manager
	mgr = testenv.New(testenv.Deps{Runtime: f.env.Runtime, Migrator: f.env.Migrator, Schema: f.svc,
		WaitUnloaded: func(context.Context, string) error { return nil },
		Seed: func(ctx context.Context, app string, actor uuid.UUID) error {
			_, err := mgr.EnqueueSeed(ctx, app, actor, testenv.SeedPayload{})
			return err
		}})
	if _, err := mgr.Provision(ctx, f.key, f.creator); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Reset(ctx, f.key, f.creator, testenv.ResetOptions{Seed: true, KeepMembers: true}); err != nil {
		t.Fatal(err)
	}
	ps := f.payloads(t, testenv.KindSeed)
	if len(ps) != 1 || ps[0].App != f.key || ps[0].CreatedBy != f.creator {
		t.Fatalf("%+v", ps)
	}
}
