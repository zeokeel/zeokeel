package bi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/bi"
)

func compileJSONSchema(t *testing.T, raw json.RawMessage) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	if err := c.AddResource("urn:t", doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("urn:t")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func validateAgainst(t *testing.T, s *jsonschema.Schema, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	doc, _ := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err := s.Validate(doc); err != nil {
		t.Errorf("%s 不符合 schema: %v", b, err)
	}
}

type fakeSetter struct {
	key, password string
	exists        bool
	err           error
}

func (f *fakeSetter) BILoginExists(_ context.Context, key string) (bool, error) { return f.exists, nil }
func (f *fakeSetter) SetBILoginPassword(_ context.Context, key, password string) error {
	f.key, f.password = key, password
	return f.err
}

func TestCredentialsResetSpecStatic(t *testing.T) {
	s := bi.CredentialsResetSpec("crm", bi.CredentialDeps{Store: &fakeSetter{exists: true}})
	if s.ID != "crm.bi.credentials.reset" || s.App != "crm" || s.Scope != contract.ScopeApp || s.Kind != contract.KindMutation {
		t.Errorf("spec = %+v", s)
	}
	if s.Risk != contract.RiskHigh || s.Confirm != contract.ConfirmHuman || s.Reauth || !s.Idempotent {
		t.Errorf("high / human / 幂等：%+v", s)
	}
	if len(s.SecretOutput) != 1 || s.SecretOutput[0] != "password" {
		t.Errorf("密码只返回一次：SecretOutput = %v", s.SecretOutput)
	}
	if s.Tier != contract.TierExtended || !s.Expose.MCP || !s.Expose.UI || s.Handler == nil || len(s.Examples) == 0 {
		t.Errorf("暴露：%+v", s)
	}
	var in struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(s.Input, &in); err != nil || in.Properties["idempotency_key"] == nil {
		t.Errorf("inputSchema 必须声明 idempotency_key：%s", s.Input)
	}
	is := compileJSONSchema(t, s.Input)
	for _, ex := range s.Examples {
		var v any
		_ = json.Unmarshal(ex.Input, &v)
		validateAgainst(t, is, v)
	}
}

func TestCredentialsResetHandler(t *testing.T) {
	f := &fakeSetter{exists: true}
	s := bi.CredentialsResetSpec("crm", bi.CredentialDeps{Store: f})
	res, err := s.Handler(context.Background(), &contract.Call{CapabilityID: s.ID, Args: json.RawMessage(`{}`),
		Principal: &contract.Principal{UserID: uuid.New()}})
	if err != nil {
		t.Fatal(err)
	}
	validateAgainst(t, compileJSONSchema(t, s.Output), res.Value)
	out := res.Value.(bi.Credentials)
	if out.Username != "zeokeel_bi_crm" || out.Schema != "app_crm_bi" || f.key != "crm" || out.Password != f.password {
		t.Errorf("out = %+v, setter = %+v", out, f)
	}
	if len(out.Password) != 43 { // 32 字节 base64url 无填充
		t.Errorf("密码长度 = %d", len(out.Password))
	}
	res2, _ := s.Handler(context.Background(), &contract.Call{CapabilityID: s.ID, Args: json.RawMessage(`{}`)})
	if res2.Value.(bi.Credentials).Password == out.Password {
		t.Error("每次重置生成新密码")
	}
}

func TestCredentialsResetNotEnabled(t *testing.T) {
	s := bi.CredentialsResetSpec("crm", bi.CredentialDeps{Store: &fakeSetter{exists: false}})
	_, err := s.Handler(context.Background(), &contract.Call{CapabilityID: s.ID, Args: json.RawMessage(`{}`)})
	if ce := contract.AsError(err); ce == nil || ce.Code != contract.CodeInvalidInput {
		t.Fatalf("未开启 BI 应返回 invalid_input，got %v", err)
	}
}

func TestCredentialsResetStoreError(t *testing.T) {
	boom := errors.New("boom")
	s := bi.CredentialsResetSpec("crm", bi.CredentialDeps{Store: &fakeSetter{exists: true, err: boom}})
	if _, err := s.Handler(context.Background(), &contract.Call{CapabilityID: s.ID, Args: json.RawMessage(`{}`)}); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestCredentialsResetAuthorize(t *testing.T) {
	called := false
	s := bi.CredentialsResetSpec("crm", bi.CredentialDeps{Store: &fakeSetter{}, Authorize: func(context.Context, *contract.Principal, json.RawMessage) error {
		called = true
		return nil
	}})
	if s.Authorize == nil || s.Authorize(context.Background(), &contract.Principal{}, nil) != nil || !called {
		t.Error("Authorize 应使用注入的应用管理员判定")
	}
	s = bi.CredentialsResetSpec("crm", bi.CredentialDeps{Store: &fakeSetter{}})
	if err := s.Authorize(context.Background(), &contract.Principal{UserID: uuid.New()}, nil); contract.AsError(err) == nil {
		t.Error("未注入判定时默认拒绝")
	}
}

func TestIntegrationCredentialsReset(t *testing.T) {
	e := newBIApp(t)
	s := bi.CredentialsResetSpec(e.key, bi.CredentialDeps{Store: bi.PoolStore{DB: e.env.Migrator}})
	res, err := s.Handler(context.Background(), &contract.Call{CapabilityID: s.ID, Args: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.biConn(t, res.Value.(bi.Credentials).Password)
	if err != nil {
		t.Fatalf("新密码应能登录：%v", err)
	}
	c.Close(context.Background())
	// 未开启 BI 的应用：登录角色不存在。
	other := e.env.NewApp(t)
	s = bi.CredentialsResetSpec(other, bi.CredentialDeps{Store: bi.PoolStore{DB: e.env.Migrator}})
	if _, err := s.Handler(context.Background(), &contract.Call{CapabilityID: s.ID, Args: json.RawMessage(`{}`)}); contract.AsError(err) == nil {
		t.Fatalf("未开启 BI：%v", err)
	}
}
