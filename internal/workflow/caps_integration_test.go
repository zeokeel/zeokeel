package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

func compileTestSchema(t *testing.T, name string, raw json.RawMessage) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	if err := c.AddResource("urn:"+name, doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("urn:" + name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return s
}

func validateTest(t *testing.T, s *jsonschema.Schema, v any) error {
	t.Helper()
	b, _ := json.Marshal(v)
	doc, _ := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	return s.Validate(doc)
}

// 能力描述的静态不变式（registry.Build 的子集；本层不能导入 registry）。
func TestAppCapabilitiesSpecs(t *testing.T) {
	e, _ := New(Deps{DB: nilBeginner{}, Defs: NewCatalog(nil, testEngine, "paas.example.com")})
	specs := e.AppCapabilities("crm")
	want := []string{"approval.list_tasks", "approval.list_instances", "approval.get", "approval.decide", "approval.return_to", "approval.withdraw", "approval.transfer",
		"approval.add_signer", "approval.reassign", "job.get", "job.cancel", "flow.list", "flow.get", "flow.cancel", "inbound.list", "inbound.logs", "sla.get"}
	if len(specs) != len(want) {
		t.Fatalf("%d", len(specs))
	}
	for i, s := range specs {
		if s.ID != "crm."+want[i] || s.App != "crm" || s.Scope != contract.ScopeApp || s.Description == "" || len(s.Examples) == 0 || s.Handler == nil {
			t.Fatalf("%+v", s)
		}
		in := compileTestSchema(t, s.ID+"/in", s.Input)
		compileTestSchema(t, s.ID+"/out", s.Output)
		for _, x := range s.Examples {
			var v any
			json.Unmarshal(x.Input, &v)
			if err := validateTest(t, in, v); err != nil {
				t.Fatalf("%s 示例输入: %v", s.ID, err)
			}
		}
		if s.Kind == contract.KindMutation && (!s.Idempotent || !bytes.Contains(s.Input, []byte(`"idempotency_key"`))) {
			t.Fatalf("%s 写能力必须幂等", s.ID)
		}
	}
}

type nilBeginner struct{}

func (nilBeginner) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return nil, nil }

func callCap(t *testing.T, e *Engine, app, id string, p *contract.Principal, args string) (map[string]any, error) {
	t.Helper()
	for _, s := range e.AppCapabilities(app) {
		if s.ID == appKey(app)+"."+id {
			res, err := s.Handler(context.Background(), &contract.Call{CapabilityID: s.ID, Principal: p, Args: json.RawMessage(args)})
			if err != nil {
				return nil, err
			}
			out := compileTestSchema(t, s.ID+"/out", s.Output)
			if err := validateTest(t, out, res.Value); err != nil {
				t.Fatalf("%s 输出不符合 outputSchema: %v", s.ID, err)
			}
			b, _ := json.Marshal(res.Value)
			var m map[string]any
			json.Unmarshal(b, &m)
			return m, nil
		}
	}
	t.Fatalf("没有能力 %s", id)
	return nil, nil
}

func TestApprovalCapabilitiesFlow(t *testing.T) {
	f := newApprovalFixture(t, approvalResource("big", "apv_big", twoSteps))
	id, _ := f.start(t, "big", map[string]any{"name": "单"})
	out, err := callCap(t, f.e, f.app, "approval.list_tasks", p(f.a1), `{}`)
	if err != nil {
		t.Fatal(err)
	}
	items := out["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["approval"] != "big" {
		t.Fatalf("%+v", out)
	}
	taskID := items[0].(map[string]any)["taskId"].(string)
	if _, err := callCap(t, f.e, f.app, "approval.get", p(uuid.New()), `{"id":"`+id.String()+`"}`); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("无关用户不可见: %v", err)
	}
	g, err := callCap(t, f.e, f.app, "approval.get", p(f.a1), `{"id":"`+id.String()+`"}`)
	if err != nil || len(g["tasks"].([]any)) != 2 {
		t.Fatalf("%v %v", g, err)
	}
	d, err := callCap(t, f.e, f.app, "approval.decide", p(f.a1), `{"taskId":"`+taskID+`","decision":"approve"}`)
	if err != nil || d["status"] != ApprovalApproved {
		t.Fatalf("%v %v", d, err)
	}
	l, err := callCap(t, f.e, f.app, "approval.list_instances", p(f.initiator), `{}`)
	if err != nil || len(l["items"].([]any)) != 1 {
		t.Fatalf("%v %v", l, err)
	}
	if _, err := callCap(t, f.e, f.app, "approval.list_instances", p(f.a1), `{"role":"all"}`); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatal(err)
	}
	if l, _ := callCap(t, f.e, f.app, "approval.list_instances", p(f.a1), `{"role":"involved"}`); len(l["items"].([]any)) != 1 {
		t.Fatal(l)
	}
}

func TestJobCapabilitiesOwnership(t *testing.T) {
	te := newTestEnv(t)
	owner, other, admin := uuid.New(), uuid.New(), uuid.New()
	te.dir.admins = []uuid.UUID{admin}
	id := enqueueUserJob(t, te, owner)
	args := `{"id":"` + id.String() + `"}`
	if _, err := callCap(t, te.e, te.app, "job.get", p(other), args); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("非本人: %v", err)
	}
	if g, err := callCap(t, te.e, te.app, "job.get", p(owner), args); err != nil || g["status"] != queue.StatusQueued {
		t.Fatal(g, err)
	}
	if _, err := callCap(t, te.e, "zzother", "job.get", p(owner), args); contract.AsError(err).Code != contract.CodeNotFound {
		t.Fatalf("其他应用: %v", err)
	}
	if c, err := callCap(t, te.e, te.app, "job.cancel", p(admin), args); err != nil || c["status"] != queue.StatusCancelled {
		t.Fatal(c, err)
	}
}

func TestFlowCapabilities(t *testing.T) {
	te := newTestEnv(t)
	admin := uuid.New()
	te.dir.admins = []uuid.UUID{admin}
	te.publish(t, 1, wfResource("a", "flw_a", flowSpec(te.app, `{"type": "x.y"}`, `[{"w": {"wait": {"hours": 1}}}]`)))
	te.emit(t, "x.y", te.app+"/o", map[string]any{})
	te.runJobs(t, 10)
	if _, err := callCap(t, te.e, te.app, "flow.list", p(uuid.New()), `{}`); contract.AsError(err).Code != contract.CodeForbidden {
		t.Fatal(err)
	}
	l, err := callCap(t, te.e, te.app, "flow.list", p(admin), `{"workflow":"a","status":"waiting"}`)
	if err != nil || len(l["items"].([]any)) != 1 {
		t.Fatal(l, err)
	}
	id := l["items"].([]any)[0].(map[string]any)["id"].(string)
	g, err := callCap(t, te.e, te.app, "flow.get", p(admin), `{"id":"`+id+`"}`)
	if err != nil || len(g["steps"].([]any)) != 1 {
		t.Fatal(g, err)
	}
	c, err := callCap(t, te.e, te.app, "flow.cancel", p(admin), `{"id":"`+id+`"}`)
	if err != nil || c["status"] != FlowCancelled {
		t.Fatal(c, err)
	}
	// 排队中的推进任务成为空操作
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.job SET run_at = now() WHERE app_key = $1 AND status = 'queued'`, te.app)
		return err
	})
	te.runJobs(t, 5)
	if in := te.instances(t)[0]; in.Status != FlowCancelled {
		t.Fatal(in.Status)
	}
}

func enqueueUserJob(t *testing.T, te *testEnv, owner uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	te.platformTx(t, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, _, err = queue.Enqueue(ctx, tx, queue.NewJob{Queue: queue.QueueDefault, Kind: "data.import", AppKey: te.app, CreatedBy: owner,
			Payload: json.RawMessage(`{}`), UniqueKey: "imp-" + owner.String()})
		return err
	})
	return id
}
