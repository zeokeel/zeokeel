package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 身份提供方类型（platform.idp.kind，第 9.1 节）。
const (
	IdPKindOIDC = "oidc"
	IdPKindLDAP = "ldap"
)

// idpSecretPurpose 是 IdP 密钥（OIDC client_secret、LDAP 绑定密码）的加密用途（第 4.4 节）。
const idpSecretPurpose = "idp"

// cacheIdP 是 cache_invalidate 事件中身份提供方配置缓存的名称（第 4.3 节）。
const cacheIdP = "idp"

type idpOut struct {
	ID          uuid.UUID       `json:"id"`
	Kind        string          `json:"kind"`
	Name        string          `json:"name"`
	Enabled     bool            `json:"enabled"`
	Config      json.RawMessage `json:"config"`
	HasSecret   bool            `json:"hasSecret"`
	Sync        json.RawMessage `json:"sync"`
	LinkedUsers int             `json:"linkedUsers"`
}

var cronRE = regexp.MustCompile(`^[0-9*,/\-]+( [0-9*,/\-]+){4}$`)

const idpProps = `"id":{"type":"string","format":"uuid"},"kind":{"type":"string","enum":["oidc","ldap","wecom","dingtalk","feishu"]},"name":{"type":"string"},"enabled":{"type":"boolean"},` +
	`"config":{"type":"object"},"hasSecret":{"type":"boolean"},"sync":{"type":["object","null"]},"linkedUsers":{"type":"integer","minimum":0}`

var idpOutSchema = outSchema(idpProps, "id", "kind", "name", "enabled", "config", "hasSecret", "linkedUsers")

func (s *Service) idpSpecs() []contract.CapabilitySpec {
	idIn := prop("id", uuidType)
	list := querySpec("platform.idp.list", "身份提供方列表", "列出已配置的身份提供方（OIDC、LDAP、企业微信、钉钉、飞书）及其组织同步设置。不返回密钥。",
		"", outSchema(`"items":{"type":"array","items":`+idpOutSchema+`}`, "items"), s.idpList, ex("全部身份提供方", `{}`, ""))
	get := querySpec("platform.idp.get", "身份提供方详情", "读取身份提供方的配置、组织同步设置与已关联的用户数。不返回密钥。",
		idIn, idpOutSchema, s.idpGet, ex("读取企业微信登录配置", `{"id":"`+exIdPOIDC+`"}`, ""))
	get.Input = json.RawMessage(objSchema(idIn, "id"))

	configS := `{"type":"object","description":"字段见规格第 9.1.1 节（camelCase）。共用：existingUsersOnly、linkEmail、linkUsername（默认均 false）；` +
		`oidc：issuer（https）、clientId、scopes（含 openid）、endpoints、claims（subject、username、email、emailVerified、name）、useUserInfo、tokenAuthMethod；` +
		`ldap：url（ldap:// 或 ldaps://）、startTls、allowInsecure、bindDn、baseDn、userFilter（含 {username}）、attributes（subject、username、email、name）、emailVerified；` +
		`wecom / dingtalk / feishu：clientId（企业微信 corpId、钉钉 AppKey、飞书 App ID）、agentId（企业微信必填）、corpId（钉钉）、domain（飞书 feishu|lark）、` +
		`subjectField（飞书 user_id|union_id|open_id）、qrLogin、inAppLogin、messaging、messageKinds、emailVerified"}`
	syncS := `{"type":"object","description":"组织同步：provider（oidc 为 wecom 或 dingtalk，ldap 为 ldap，wecom / dingtalk / feishu 为同名提供方）、enabled、schedule（cron 五段，默认每天 02:00）、corpId（OIDC 类型的企业微信）、rootDepartment、handoverTo、managerFrom",` +
		`"properties":{"provider":{"type":"string","enum":["wecom","dingtalk","feishu","ldap"]},"enabled":{"type":"boolean"},"schedule":{"type":"string","maxLength":100},` +
		`"corpId":{"type":"string","maxLength":100},"rootDepartment":{"type":"string","maxLength":100},` +
		`"handoverTo":{"type":"string","enum":["manager","none"]},"managerFrom":{"type":"string","enum":["explicit","deptLeader"]}},"required":["provider","enabled"],"additionalProperties":false}`
	secretS := `{"type":"string","minLength":1,"maxLength":4096,"description":"OIDC 的 client_secret、LDAP 绑定密码，或企业微信 / 钉钉 / 飞书的应用 Secret（也可为 {\"app\":…,\"contact\":…}，contact 为通讯录 Secret）；加密保存，之后不再返回"}`
	nameS := `{"type":"string","minLength":1,"maxLength":100}`
	create := mutationSpec("platform.idp.create", "新建身份提供方",
		"配置 OIDC（Azure AD、Okta 等）、LDAP，或企业微信、钉钉、飞书的扫码与客户端内免登录，可同时配置组织同步与工作通知。密钥加密保存。",
		contract.RiskHigh, false,
		prop("kind", `{"type":"string","enum":["oidc","ldap","wecom","dingtalk","feishu"]}`)+","+prop("name", nameS)+","+prop("enabled", `{"type":"boolean","default":true}`)+","+
			prop("config", configS)+","+prop("secret", secretS)+","+prop("sync", syncS),
		idpOutSchema, []string{"kind", "name", "config"}, s.idpCreate,
		ex("配置钉钉扫码登录、工作通知与通讯录同步", `{"kind":"dingtalk","name":"钉钉","secret":"ding-app-secret","config":{"clientId":"dingabcdef123456","agentId":"3000001","messaging":true},`+
			`"sync":{"provider":"dingtalk","enabled":true}}`, ""),
		ex("配置飞书登录与通讯录同步", `{"kind":"feishu","name":"飞书","secret":"feishu-app-secret","config":{"clientId":"cli_a1b2c3","messaging":true},`+
			`"sync":{"provider":"feishu","enabled":true}}`, ""),
		ex("配置 AD 登录", `{"kind":"ldap","name":"公司 AD","secret":"bind-password","config":{"url":"ldaps://ad.example.com","bindDn":"cn=zeokeel,ou=svc,dc=example,dc=com","baseDn":"ou=staff,dc=example,dc=com"}}`, ""))
	create.Annotations = contract.Annotations{}
	create.SecretInput = []string{"secret"}
	update := mutationSpec("platform.idp.update", "修改身份提供方",
		"修改名称、启用状态、配置（整体替换，按原类型校验）、密钥或组织同步设置；secret 或 sync 传 null 表示清除。类型不可修改。",
		contract.RiskHigh, true,
		idIn+","+prop("name", nameS)+","+prop("enabled", `{"type":"boolean"}`)+","+prop("config", configS)+","+
			prop("secret", `{"type":["string","null"],"minLength":1,"maxLength":4096}`)+","+prop("sync", `{"anyOf":[`+syncS+`,{"type":"null"}]}`),
		idpOutSchema, []string{"id"}, s.idpUpdate,
		ex("暂停企业微信登录", `{"id":"`+exIdPOIDC+`","enabled":false}`, ""),
		ex("开启 AD 每晚同步", `{"id":"`+exIdPLDAP+`","sync":{"provider":"ldap","enabled":true,"schedule":"30 1 * * *"}}`, ""))
	update.SecretInput = []string{"secret"}
	del := mutationSpec("platform.idp.delete", "删除身份提供方", "删除没有关联用户的身份提供方；已有用户通过它登录时请改为停用。",
		contract.RiskHigh, true, idIn, outSchema(`"id":{"type":"string","format":"uuid"}`, "id"), []string{"id"}, s.idpDelete,
		ex("删除未使用的配置", `{"id":"`+exIdPOld+`"}`, `{"id":"`+exIdPOld+`"}`))
	sync := mutationSpec("platform.idp.sync", "立即同步组织",
		"立即按身份提供方的组织同步设置同步部门与人员（后台任务）；已有排队或执行中的同步任务时返回该任务。外部系统为准，手工创建的部门与人员不受影响。",
		contract.RiskHigh, false, idIn,
		outSchema(`"jobId":{"type":"string","format":"uuid"},"status":{"type":"string","enum":["queued","running"]}`, "jobId", "status"),
		[]string{"id"}, s.idpSync, ex("同步企业微信通讯录", `{"id":"`+exIdPOIDC+`"}`, ""))
	sync.Kind = contract.KindJob
	return []contract.CapabilitySpec{list, get, create, update, del, sync}
}

// decodeStrict 解码并拒绝未声明的字段。
func decodeStrict(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func boolDefault(p **bool, def bool) {
	if *p == nil {
		*p = &def
	}
}

// normalizeIdPConfig 按类型校验 config 并补默认值，返回规范化的 JSON。
func normalizeIdPConfig(kind string, raw json.RawMessage) (json.RawMessage, error) {
	bad := func(msg string) error { return validation("config", reasonInvalid, msg) }
	switch kind {
	case IdPKindOIDC:
		var c OIDCConfig
		if err := decodeStrict(raw, &c); err != nil {
			return nil, bad("OIDC 配置无效: " + err.Error())
		}
		if err := c.Validate(); err != nil {
			return nil, bad(err.Error())
		}
		if c.Scopes == nil {
			c.Scopes = slices.Clone(DefaultOIDCScopes)
		}
		return json.Marshal(c)
	case IdPKindLDAP:
		var c LDAPConfig
		if err := decodeStrict(raw, &c); err != nil {
			return nil, bad("LDAP 配置无效: " + err.Error())
		}
		if err := c.Validate(); err != nil {
			return nil, bad(err.Error())
		}
		c.UserFilter = c.Filter()
		return json.Marshal(c)
	case IdPKindWeCom, IdPKindDingTalk, IdPKindFeishu:
		var c IMConfig
		if err := decodeStrict(raw, &c); err != nil {
			return nil, bad("配置无效: " + err.Error())
		}
		if err := c.Validate(kind); err != nil {
			return nil, bad(err.Error())
		}
		c.normalize(kind)
		return json.Marshal(c)
	}
	return nil, validation("kind", reasonInvalid, "未知的身份提供方类型")
}

// normalizeSync 校验组织同步配置：提供方与 IdP 类型匹配、schedule 为 cron 五段式。
func normalizeSync(kind string, raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var c OrgSyncConfig
	if err := decodeStrict(raw, &c); err != nil {
		return nil, validation("sync", reasonInvalid, "组织同步配置无效: "+err.Error())
	}
	allowed := map[string][]string{IdPKindOIDC: {SyncProviderWeCom, SyncProviderDingTalk}, IdPKindLDAP: {SyncProviderLDAP},
		IdPKindWeCom: {SyncProviderWeCom}, IdPKindDingTalk: {SyncProviderDingTalk}, IdPKindFeishu: {SyncProviderFeishu}}
	if !slices.Contains(allowed[kind], c.Provider) {
		return nil, validation("sync", reasonInvalid, fmt.Sprintf("%s 类型的身份提供方不支持同步提供方 %s", kind, c.Provider))
	}
	if err := c.Validate(); err != nil {
		return nil, validation("sync", reasonInvalid, err.Error())
	}
	if c.Schedule == "" {
		c.Schedule = DefaultSyncSchedule
	}
	if !cronRE.MatchString(c.Schedule) {
		return nil, validation("sync", reasonInvalid, "schedule 必须是五段式 cron 表达式，例如 0 2 * * *")
	}
	return json.Marshal(c)
}

const idpCols = `i.id, i.kind, i.name, i.enabled, i.config, i.secret IS NOT NULL, i.sync,
       (SELECT count(*) FROM platform.user_identity ui WHERE ui.idp_id = i.id)`

func scanIdP(row pgx.Row) (*idpOut, error) {
	var o idpOut
	var cfg, sync []byte
	if err := row.Scan(&o.ID, &o.Kind, &o.Name, &o.Enabled, &cfg, &o.HasSecret, &sync, &o.LinkedUsers); err != nil {
		return nil, err
	}
	o.Config = cfg
	o.Sync = json.RawMessage("null")
	if len(sync) > 0 {
		o.Sync = sync
	}
	return &o, nil
}

func loadIdP(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (*idpOut, error) {
	q := `SELECT ` + idpCols + ` FROM platform.idp i WHERE i.id = $1`
	if lock {
		q += ` FOR UPDATE OF i`
	}
	o, err := scanIdP(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("身份提供方")
	}
	return o, err
}

func (s *Service) idpList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	items := []*idpOut{}
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+idpCols+` FROM platform.idp i ORDER BY i.name, i.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			o, err := scanIdP(rows)
			if err != nil {
				return err
			}
			items = append(items, o)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return result(map[string]any{"items": items}), nil
}

func (s *Service) idpGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	var o *idpOut
	err = s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		o, err = loadIdP(ctx, tx, id, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(o), nil
}

func (s *Service) encryptIdPSecret(kind string, secret *string) (*string, error) {
	if secret == nil {
		return nil, nil
	}
	plain, err := normalizeIdPSecret(kind, *secret)
	if err != nil {
		return nil, validation("secret", reasonInvalid, err.Error())
	}
	if s.d.EncryptSecret == nil {
		return nil, contract.Errorf(contract.CodeUnavailable, "密钥加密服务未启用")
	}
	enc, err := s.d.EncryptSecret(idpSecretPurpose, plain)
	if err != nil {
		return nil, fmt.Errorf("加密身份提供方密钥: %w", err)
	}
	return &enc, nil
}

func notifyIdPChanged(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	return store.NotifyEvent(ctx, tx, store.Event{Type: store.EventCacheInvalidate, Cache: cacheIdP, Key: id.String()})
}

func (s *Service) idpCreate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Kind    string          `json:"kind"`
		Name    string          `json:"name"`
		Enabled *bool           `json:"enabled"`
		Config  json.RawMessage `json:"config"`
		Secret  *string         `json:"secret"`
		Sync    json.RawMessage `json:"sync"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	boolDefault(&in.Enabled, true)
	cfg, err := normalizeIdPConfig(in.Kind, in.Config)
	if err != nil {
		return nil, err
	}
	sync, err := normalizeSync(in.Kind, in.Sync)
	if err != nil {
		return nil, err
	}
	secret, err := s.encryptIdPSecret(in.Kind, in.Secret)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		id := s.d.NewID()
		if err := checkSyncProviderUnique(ctx, tx, id, sync); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO platform.idp (id, kind, name, config, secret, enabled, sync) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			id, in.Kind, in.Name, []byte(cfg), secret, *in.Enabled, nullJSON(sync)); err != nil {
			return nil, err
		}
		if err := notifyIdPChanged(ctx, tx, id); err != nil {
			return nil, err
		}
		o, err := loadIdP(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: o, Ident: map[string]any{"id": id}}, nil
	})
}

// checkSyncProviderUnique 要求同一提供方同时只有一个 IdP 启用组织同步（第 9.4.2 节：同步部门按 code 前缀 "<provider>:" 归属）。
// 以事务级 advisory lock 串行化并发的创建与修改。
func checkSyncProviderUnique(ctx context.Context, tx pgx.Tx, self uuid.UUID, sync json.RawMessage) error {
	if len(sync) == 0 {
		return nil
	}
	var c OrgSyncConfig
	if err := json.Unmarshal(sync, &c); err != nil || !c.Enabled {
		return nil
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('zeokeel:idp_sync:' || $1, 0))`, c.Provider); err != nil {
		return fmt.Errorf("锁定同步提供方: %w", err)
	}
	var other string
	err := tx.QueryRow(ctx, `SELECT name FROM platform.idp WHERE id <> $1 AND sync->>'provider' = $2 AND (sync->>'enabled')::boolean LIMIT 1`,
		self, c.Provider).Scan(&other)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("检查同步提供方: %w", err)
	}
	e := contract.Errorf(contract.CodeConflict, "身份提供方 %s 已启用 %s 组织同步，同一提供方只能有一个身份提供方启用同步", other, c.Provider)
	e.Hint = "请先关闭另一个身份提供方的组织同步"
	return e
}

// nullJSON 把空的 JSON 转为 SQL NULL。
func nullJSON(raw json.RawMessage) []byte {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

func (s *Service) idpUpdate(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var raw map[string]json.RawMessage
	if err := decodeArgs(c, &raw); err != nil {
		return nil, err
	}
	var id uuid.UUID
	if err := json.Unmarshal(raw["id"], &id); err != nil {
		return nil, contract.Errorf(contract.CodeInvalidInput, "id 无效")
	}
	var plain *string
	if v, ok := raw["secret"]; ok {
		if err := json.Unmarshal(v, &plain); err != nil {
			return nil, contract.Errorf(contract.CodeInvalidInput, "secret 无效")
		}
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cur, err := loadIdP(ctx, tx, id, true)
		if err != nil {
			return nil, err
		}
		secret, err := s.encryptIdPSecret(cur.Kind, plain)
		if err != nil {
			return nil, err
		}
		set := func(col string, v any) error {
			_, err := tx.Exec(ctx, `UPDATE platform.idp SET `+col+` = $2 WHERE id = $1`, id, v)
			return err
		}
		if v, ok := raw["name"]; ok {
			var name string
			if err := json.Unmarshal(v, &name); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "name 无效")
			}
			if err := set("name", name); err != nil {
				return nil, err
			}
		}
		if v, ok := raw["enabled"]; ok {
			var en bool
			if err := json.Unmarshal(v, &en); err != nil {
				return nil, contract.Errorf(contract.CodeInvalidInput, "enabled 无效")
			}
			if err := set("enabled", en); err != nil {
				return nil, err
			}
		}
		if v, ok := raw["config"]; ok {
			cfg, err := normalizeIdPConfig(cur.Kind, v)
			if err != nil {
				return nil, err
			}
			if err := set("config", []byte(cfg)); err != nil {
				return nil, err
			}
		}
		if v, ok := raw["sync"]; ok {
			sync, err := normalizeSync(cur.Kind, v)
			if err != nil {
				return nil, err
			}
			if err := checkSyncProviderUnique(ctx, tx, id, sync); err != nil {
				return nil, err
			}
			if err := set("sync", nullJSON(sync)); err != nil {
				return nil, err
			}
		}
		if _, ok := raw["secret"]; ok {
			if err := set("secret", secret); err != nil {
				return nil, err
			}
		}
		if err := notifyIdPChanged(ctx, tx, id); err != nil {
			return nil, err
		}
		o, err := loadIdP(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		// 停用或改配置后不再提供登录：不能是最后一个可用的登录方式（ADR-423）
		if idpLoginOffered(cur) && !idpLoginOffered(o) {
			if err := ensureOtherLoginTx(ctx, tx, id); err != nil {
				return nil, err
			}
		}
		return &outcome{Value: o, Ident: map[string]any{"id": id}}, nil
	})
}

func (s *Service) idpDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cur, err := loadIdP(ctx, tx, id, true)
		if err != nil {
			return nil, err
		}
		if cur.LinkedUsers > 0 {
			e := contract.Errorf(contract.CodeConflict, "已有 %d 个用户关联该身份提供方，不能删除", cur.LinkedUsers)
			e.Hint = "请改为停用（enabled = false）"
			return nil, e
		}
		if idpLoginOffered(cur) {
			if err := ensureOtherLoginTx(ctx, tx, id); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM platform.idp WHERE id = $1`, id); err != nil {
			return nil, err
		}
		if err := notifyIdPChanged(ctx, tx, id); err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"id": id}}, nil
	})
}

// enqueueJobSQL 是第 11.1.3 节的入队语句（去重写出部分索引的谓词）。
const enqueueJobSQL = `INSERT INTO platform.job (id, queue, kind, app_key, payload, priority, run_at, max_attempts,
                          status, unique_key, created_by, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'queued', $9, $10, now())
ON CONFLICT (unique_key) WHERE unique_key IS NOT NULL AND status IN ('queued','running')
DO NOTHING`

func (s *Service) idpSync(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	id, err := decodeID(c)
	if err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		cur, err := loadIdP(ctx, tx, id, false)
		if err != nil {
			return nil, err
		}
		var sc OrgSyncConfig
		if string(cur.Sync) == "null" || json.Unmarshal(cur.Sync, &sc) != nil || !sc.Enabled {
			return nil, contract.Errorf(contract.CodeInvalidInput, "该身份提供方未启用组织同步")
		}
		jobID, status, err := s.enqueueIdPSync(ctx, tx, id, c.Principal.UserID)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: map[string]any{"jobId": jobID, "status": status}}, nil
	})
}

// enqueueIdPSync 入队 idp.sync 任务（queue = maintenance，unique_key = idp.sync:<IdP ID>）；
// 已有排队或执行中的同步任务时不重复入队，返回已有任务。
func (s *Service) enqueueIdPSync(ctx context.Context, tx pgx.Tx, id, createdBy uuid.UUID) (uuid.UUID, string, error) {
	jobID := s.d.NewID()
	payload, _ := json.Marshal(map[string]any{"idpId": id})
	key := JobKindIdPSync + ":" + id.String()
	tag, err := tx.Exec(ctx, enqueueJobSQL, jobID, "maintenance", JobKindIdPSync, nil, payload, 0, s.d.Now(), 3, key, createdBy)
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("入队同步任务: %w", err)
	}
	status := "queued"
	if tag.RowsAffected() == 0 {
		if err := tx.QueryRow(ctx, `SELECT id, status FROM platform.job WHERE unique_key = $1 AND status IN ('queued','running')`, key).
			Scan(&jobID, &status); err != nil {
			return uuid.Nil, "", fmt.Errorf("读取已有同步任务: %w", err)
		}
	} else if err := store.Notify(ctx, tx, store.ChannelJobs, "maintenance"); err != nil {
		return uuid.Nil, "", err
	}
	return jobID, status, nil
}
