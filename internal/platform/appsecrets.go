package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 应用密钥（第 4.6.2 节）：<app>.secret.list / set / delete（仅界面、仅应用 admin，第 10.4.2 节、第 10.12 节）。
// 数据在 app_<key>_sys.secret，以 zeokeel_app_<key>_rw 读写；值以平台 DEK（dek_platform_secrets，第 4.4 节）
// 信封加密后保存，流程执行器（Webhook 签名、连接器认证）经 workflow.Deps.Secrets 解密同一列。
// 能力级授权（仅应用 admin）由 authz 的默认拒绝规则判定（第 8.11 节：未列出的应用能力仅应用 admin）。

// MaxAppSecretBytes 是密钥值的上限（字节）。
const MaxAppSecretBytes = 8192

// secretNameSchema 是 api_name 规则（第 00 章：^[a-z][a-z0-9]*(_[a-z0-9]+)*$，1–48 字符）。
const secretNameSchema = `{"type":"string","minLength":1,"maxLength":48,"pattern":"^[a-z][a-z0-9]*(_[a-z0-9]+)*$","description":"DSL 中 secretRef 引用的名称（api_name 规则）"}`

// AppSecretsOptions 配置 AppSecrets。
type AppSecretsOptions struct {
	DB store.Beginner // runtime 连接池
	// Encrypt 以信封加密（第 4.4 节）加密密钥值，返回 v1:<dek_id>:<nonce>:<ciphertext>；为空时 set 返回 unavailable。
	Encrypt func(plaintext string) (string, error)
	// Refs 查找已发布 DSL 中对密钥的引用（delete 时被引用则 conflict）；为空时不检查。
	Refs  SecretRefs
	Now   func() time.Time
	NewID func() uuid.UUID
}

// SecretRefs 返回应用当前已发布 DSL 中引用密钥 name 的位置（webhooks[].secretRef、Connector.spec.auth.secretRef），
// 由 cmd/zeokeel 以应用快照实现（platform 不读 DSL）。
type SecretRefs interface {
	SecretReferences(ctx context.Context, app, name string) ([]string, error)
}

// AppSecrets 提供 <app>.secret.* 能力。
type AppSecrets struct {
	o AppSecretsOptions
}

// NewAppSecrets 创建 AppSecrets。
func NewAppSecrets(o AppSecretsOptions) *AppSecrets {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.NewID == nil {
		o.NewID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	return &AppSecrets{o: o}
}

const secretsSQLList = `SELECT name, purpose, created_by, created_at, updated_at FROM {{sys}}.secret ORDER BY name`

// secretsSQLUpsert 插入或替换密钥；inserted 区分新建与替换。
const secretsSQLUpsert = `INSERT INTO {{sys}}.secret AS s (name, purpose, ciphertext, created_by, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $5)
ON CONFLICT (name) DO UPDATE SET purpose = excluded.purpose, ciphertext = excluded.ciphertext, updated_at = excluded.updated_at
RETURNING (old.name IS NULL) AS inserted`

const secretsSQLDelete = `DELETE FROM {{sys}}.secret WHERE name = $1`

func sysSQL(q string, n store.AppNames) string {
	return strings.ReplaceAll(q, "{{sys}}", pgx.Identifier{n.SysSchema}.Sanitize())
}

// SecretItem 是 <app>.secret.list 的一项（不含密钥值）。
type SecretItem struct {
	Name      string    `json:"name"`
	Purpose   string    `json:"purpose"`
	CreatedBy uuid.UUID `json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Specs 返回应用 app 的 secret.list / set / delete。
func (s *AppSecrets) Specs(app string) []contract.CapabilitySpec {
	purposeS := `{"type":"string","enum":["webhook","connector","inbound"],"description":"用途：webhook 为 Webhook 签名密钥，connector 为连接器认证，inbound 为入站接口的签名密钥或令牌"}`
	item := outSchema(prop("name", `{"type":"string"}`)+","+prop("purpose", `{"type":"string"}`)+","+prop("createdBy", uuidType)+","+
		prop("createdAt", dateTime)+","+prop("updatedAt", dateTime), "name", "purpose", "updatedAt")
	list := contract.CapabilitySpec{
		ID: app + ".secret.list", Scope: contract.ScopeApp, App: app, Kind: contract.KindQuery, Verb: contract.VerbOther,
		Title: "密钥列表", Description: "列出应用的密钥（只返回名称、用途与时间，不返回密钥值）。",
		Input: json.RawMessage(objSchema("")), Output: json.RawMessage(outSchema(prop("items", `{"type":"array","items":`+item+`}`), "items")),
		Examples: []contract.Example{ex("列出密钥", `{}`, "")}, Risk: contract.RiskLow, Confirm: contract.ConfirmNone,
		Source: contract.SourceStatic, Handler: func(ctx context.Context, c *contract.Call) (*contract.Result, error) { return s.list(ctx, app, c) },
	}
	uiOnly(&list)
	mk := func(verb, title, desc, props string, required []string, out string, h handlerFunc, exs ...contract.Example) contract.CapabilitySpec {
		sp := contract.CapabilitySpec{
			ID: app + ".secret." + verb, Scope: contract.ScopeApp, App: app, Kind: contract.KindMutation, Verb: contract.VerbOther,
			Title: title, Description: desc, Input: json.RawMessage(objSchemaIdem(true, props, required...)), Output: json.RawMessage(out),
			Examples: exs, Risk: contract.RiskHigh, Confirm: contract.ConfirmHuman, Idempotent: true, Audit: contract.AuditMutation,
			Annotations: contract.Annotations{Destructive: true}, Source: contract.SourceStatic, Handler: h,
		}
		uiOnly(&sp)
		return sp
	}
	set := mk("set", "设置密钥",
		"新建或整体替换一个密钥（DSL 中 webhooks[].secretRef、Connector 的 auth.secretRef 以名称引用）。值加密保存，之后不再返回。",
		prop("name", secretNameSchema)+","+prop("purpose", purposeS)+","+
			prop("value", fmt.Sprintf(`{"type":"string","minLength":1,"maxLength":%d,"writeOnly":true}`, MaxAppSecretBytes)),
		[]string{"name", "purpose", "value"},
		outSchema(prop("name", `{"type":"string"}`)+","+prop("created", `{"type":"boolean"}`), "name", "created"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) { return s.set(ctx, app, c) },
		ex("设置 Webhook 签名密钥", `{"name":"erp_webhook_key","purpose":"webhook","value":"whsec-0123456789"}`, ""))
	set.SecretInput = []string{"value"}
	del := mk("delete", "删除密钥", "删除一个密钥；引用它的 Webhook、连接器将无法工作。",
		prop("name", secretNameSchema), []string{"name"},
		outSchema(prop("name", `{"type":"string"}`)+","+prop("deleted", `{"type":"boolean"}`), "name", "deleted"),
		func(ctx context.Context, c *contract.Call) (*contract.Result, error) { return s.delete(ctx, app, c) },
		ex("删除密钥", `{"name":"erp_webhook_key"}`, ""))
	return []contract.CapabilitySpec{list, set, del}
}

func (s *AppSecrets) list(ctx context.Context, app string, c *contract.Call) (*contract.Result, error) {
	n, err := store.AppNamesFor(app)
	if err != nil {
		return nil, notFound("应用")
	}
	items := []SecretItem{}
	err = store.InTx(ctx, s.o.DB, store.TxOptions{Role: n.RWRole, ReadOnly: true, Session: viewSession(c)}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sysSQL(secretsSQLList, n))
		if err != nil {
			return err
		}
		var it SecretItem
		_, err = pgx.ForEachRow(rows, []any{&it.Name, &it.Purpose, &it.CreatedBy, &it.CreatedAt, &it.UpdatedAt}, func() error {
			items = append(items, it)
			return nil
		})
		return err
	})
	if appMissing(err) {
		return nil, contract.Wrap(contract.CodeUnavailable, err, "应用尚未就绪")
	}
	if err != nil {
		return nil, mapDBError(err)
	}
	return result(map[string]any{"items": items}), nil
}

func (s *AppSecrets) set(ctx context.Context, app string, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name    string `json:"name"`
		Purpose string `json:"purpose"`
		Value   string `json:"value"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if len(in.Value) > MaxAppSecretBytes {
		return nil, validation("value", reasonInvalid, fmt.Sprintf("密钥值不能超过 %d 字节", MaxAppSecretBytes))
	}
	if s.o.Encrypt == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "密钥加密不可用")
	}
	ct, err := s.o.Encrypt(in.Value)
	if err != nil {
		return nil, fmt.Errorf("加密密钥: %w", err)
	}
	// 审计参数中密钥值替换为 "***"（第 4.6.2 节）。
	audit, _ := json.Marshal(map[string]any{"name": in.Name, "purpose": in.Purpose, "value": "***"})
	return appMutate(ctx, s.o.DB, s.o.Now, s.o.NewID, app, c, func(ctx context.Context, tx pgx.Tx, n store.AppNames, now time.Time) (*appWrite, error) {
		var inserted bool
		if err := tx.QueryRow(ctx, sysSQL(secretsSQLUpsert, n), in.Name, in.Purpose, ct, c.Principal.UserID, now).Scan(&inserted); err != nil {
			return nil, err
		}
		return &appWrite{Value: map[string]any{"name": in.Name, "created": inserted}, AuditArgs: audit}, nil
	})
}

func (s *AppSecrets) delete(ctx context.Context, app string, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if s.o.Refs != nil {
		refs, err := s.o.Refs.SecretReferences(ctx, app, in.Name)
		if err != nil {
			return nil, fmt.Errorf("查找密钥引用: %w", err)
		}
		if len(refs) > 0 {
			e := contract.Errorf(contract.CodeConflict, "密钥 %s 仍被已发布的 DSL 引用：%s", in.Name, strings.Join(refs, "、"))
			e.Hint = "先在 DSL 中移除这些引用并发布，再删除密钥"
			e.Details = map[string]any{"references": refs}
			return nil, e
		}
	}
	return appMutate(ctx, s.o.DB, s.o.Now, s.o.NewID, app, c, func(ctx context.Context, tx pgx.Tx, n store.AppNames, _ time.Time) (*appWrite, error) {
		tag, err := tx.Exec(ctx, sysSQL(secretsSQLDelete, n), in.Name)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, notFound("密钥 " + in.Name)
		}
		return &appWrite{Value: map[string]any{"name": in.Name, "deleted": true}}, nil
	})
}

// appWrite 是应用级写能力在事务内的结果。
type appWrite struct {
	Value     any             // 返回值，同时作为幂等结果与审计摘要（只含标识性字段）
	AuditArgs json.RawMessage // 覆盖审计中的参数；为空时使用脱敏后的调用参数
	ObjectID  *string         // 应用审计的 object_id
	Notify    *store.Event    // 随提交送达的事件
}

// appMutate 在一个 zeokeel_app_<key>_rw 事务中执行应用级写能力（registry 第 ⑧ 步）：幂等占位、fn、
// 应用审计（第 10.8 节）、可选的 NOTIFY，提交前把幂等行置为 done。
func appMutate(ctx context.Context, db store.Beginner, nowFn func() time.Time, newID func() uuid.UUID, app string, c *contract.Call,
	fn func(ctx context.Context, tx pgx.Tx, n store.AppNames, now time.Time) (*appWrite, error)) (*contract.Result, error) {
	n, err := store.AppNamesFor(app)
	if err != nil {
		return nil, notFound("应用")
	}
	start := nowFn()
	p := c.Principal
	var res *contract.Result
	err = store.InTx(ctx, db, store.TxOptions{Role: n.RWRole, Session: viewSession(c)}, func(ctx context.Context, tx pgx.Tx) error {
		res = nil
		if c.IdempotencyKey != "" {
			row, err := store.ScanIdemRow(tx.QueryRow(ctx, svSQL("idempotency_placeholder", n), p.UserID, p.ClientID, c.CapabilityID, c.IdempotencyKey, c.ArgsHash))
			if err != nil {
				return fmt.Errorf("幂等占位: %w", err)
			}
			replayed, err := store.HandleExistingIdem(c, row)
			if err != nil || replayed != nil {
				res = replayed
				return err
			}
		}
		now := nowFn().UTC()
		w, err := fn(ctx, tx, n, now)
		if err != nil {
			return err
		}
		out, err := json.Marshal(w.Value)
		if err != nil {
			return fmt.Errorf("编码结果: %w", err)
		}
		args := w.AuditArgs
		if args == nil {
			args = store.AuditArgs(c)
		}
		chain, err := store.AppAuditChain(app)
		if err != nil {
			return err
		}
		uid, client, ch, trace := p.UserID, p.ClientID, string(p.Channel), c.RequestID
		dur := int(nowFn().Sub(start).Milliseconds())
		if _, err := store.AppendAudit(ctx, tx, chain, store.AuditEntry{ID: newID(), At: now, UserID: &uid, ClientID: &client,
			Channel: &ch, CapabilityID: c.CapabilityID, Outcome: auditOK, Args: args, ResultSummary: out,
			TraceID: &trace, DurationMS: &dur, ObjectID: w.ObjectID}); err != nil {
			return fmt.Errorf("写应用审计: %w", err)
		}
		if w.Notify != nil {
			if err := store.NotifyEvent(ctx, tx, *w.Notify); err != nil {
				return err
			}
		}
		if c.IdempotencyKey != "" {
			if _, err := tx.Exec(ctx, svSQL("idempotency_done", n), p.UserID, p.ClientID, c.CapabilityID, c.IdempotencyKey, out); err != nil {
				return fmt.Errorf("幂等行置为 done: %w", err)
			}
		}
		res = &contract.Result{Value: w.Value}
		return nil
	})
	if appMissing(err) {
		return nil, contract.Wrap(contract.CodeUnavailable, err, "应用尚未就绪")
	}
	if err != nil {
		return nil, mapDBError(err)
	}
	return res, nil
}
