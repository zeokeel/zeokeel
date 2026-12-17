package federation

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// rwTx 以 zeokeel_platform_rw 执行 fn（测试辅助）。
func rwTx(t *testing.T, env *storetest.Env, fn func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	err := store.InTx(context.Background(), env.Runtime, store.TxOptions{Role: store.RolePlatformRW, Session: store.Session{RequestID: "test"}}, fn)
	if err != nil {
		t.Fatal(err)
	}
}

// newUser 插入一个 active 普通用户。
func newUser(t *testing.T, env *storetest.Env) uuid.UUID {
	t.Helper()
	id := uuid.Must(uuid.NewV7())
	rwTx(t, env, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.users (id, username, display_name, status, created_at, updated_at)
VALUES ($1, $2, $3, 'active', now(), now())`, id, "fed_"+id.String()[:8]+id.String()[24:], "联邦测试用户")
		return err
	})
	return id
}

var _ = time.Second

// fakeCipher 是可逆的测试加密（密文不含明文）。
type fakeCipher struct{}

func (fakeCipher) Encrypt(p []byte) (string, error) {
	return "enc:" + base64.StdEncoding.EncodeToString(p), nil
}

func (fakeCipher) Decrypt(c string) ([]byte, error) {
	if !strings.HasPrefix(c, "enc:") {
		return nil, errors.New("密文格式错误")
	}
	return base64.StdEncoding.DecodeString(c[4:])
}

type fixture struct {
	env      *storetest.Env
	svc      *Service
	admin    *contract.Principal
	changes  int
	reqSeq   int
	t        *testing.T
	invokerP *contract.Principal
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	env := storetest.New(t)
	f := &fixture{env: env, t: t}
	svc, err := New(Deps{DB: env.Runtime, HTTP: testDoer(t), Cipher: fakeCipher{}, PublicURL: "https://paas.example.com",
		OnChange: func() { f.changes++ }})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	f.admin = &contract.Principal{UserID: uuid.MustParse(env.AdminUserID), ClientID: contract.ClientWebConsole, Channel: contract.ChannelUI}
	return f
}

func (f *fixture) user() *contract.Principal {
	return &contract.Principal{UserID: newUser(f.t, f.env), ClientID: "client-x", Channel: contract.ChannelMCP}
}

// specByID 在静态能力与外部能力中查找。
func (f *fixture) specByID(id string) (contract.CapabilitySpec, bool) {
	f.t.Helper()
	for _, s := range f.svc.Specs() {
		if s.ID == id {
			return s, true
		}
	}
	fed, err := f.svc.FederatedSpecs(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	for _, s := range fed {
		if s.ID == id {
			return s, true
		}
	}
	return contract.CapabilitySpec{}, false
}

// call 模拟 registry 第 ⑧ 步调用 handler：去掉 idempotency_key 放入 Call。
func (f *fixture) call(p *contract.Principal, id string, args string) (*contract.Result, error) {
	f.t.Helper()
	s, ok := f.specByID(id)
	if !ok {
		f.t.Fatalf("能力 %s 不存在", id)
	}
	return f.callSpec(s, p, args)
}

func (f *fixture) callSpec(s contract.CapabilitySpec, p *contract.Principal, args string) (*contract.Result, error) {
	f.t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &m); err != nil {
		f.t.Fatal(err)
	}
	key := ""
	if raw, ok := m["idempotency_key"]; ok {
		_ = json.Unmarshal(raw, &key)
		delete(m, "idempotency_key")
	}
	clean, _ := json.Marshal(m)
	sum := sha256.Sum256(clean)
	f.reqSeq++
	return s.Handler(context.Background(), &contract.Call{CapabilityID: s.ID, Principal: p, Args: clean, IdempotencyKey: key,
		ArgsHash: hex.EncodeToString(sum[:]), RequestID: fmt.Sprintf("req-%d", f.reqSeq)})
}

func (f *fixture) mustCall(p *contract.Principal, id, args string) map[string]any {
	f.t.Helper()
	res, err := f.call(p, id, args)
	if err != nil {
		f.t.Fatalf("%s: %v", id, err)
	}
	b, _ := json.Marshal(res.Value)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func codeOf(err error) contract.Code {
	if err == nil {
		return ""
	}
	return contract.AsError(err).Code
}

// uniquePrefix 生成测试内唯一的前缀。
func uniquePrefix() string {
	return "t" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
}
