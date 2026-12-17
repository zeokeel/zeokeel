package platform

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 企业应用卡片上的用途开关（第 23.6.1.1 节，ADR-422）与 "最后一个登录方式" 兜底（ADR-423）。
//
// 企业微信 / 钉钉 / 飞书的登录、通讯录、通知三项都落在同一条身份源上：
//   - 登录 = enabled 且 qrLogin / inAppLogin 任一开启；
//   - 通讯录 = enabled 且 sync.enabled；
//   - 通知 = enabled 且 config.messaging。
//
// 身份源 enabled = 三项中任一开启。未启用时已保存的扫码、同步、通知设置一律视为关闭，
// 开启其中一项不会顺带打开另外两项。

//go:embed idp_login.sql
var idpLoginSQLText string

var idpLoginSQL = parseNamedSQL(idpLoginSQLText)

func idpQ(name string) string { return namedQ(idpLoginSQL, "idp_login.sql", name) }

// 用途开关的键。
const (
	AppUseLogin     = "login"
	AppUseDirectory = "directory"
	AppUseNotify    = "notify"
)

// imUses 是 IM 身份源三项用途的当前状态。
type imUses struct{ Login, Directory, Notify bool }

// LoginEnabled 报告是否用于登录（扫码或客户端内免登任一开启）。
func (c *IMConfig) LoginEnabled() bool { return c.QR() || c.InApp() }

func syncEnabled(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var s OrgSyncConfig
	return json.Unmarshal(raw, &s) == nil && s.Enabled
}

// imUsesOf 计算三项用途（未启用时都为关）。
func imUsesOf(enabled bool, cfg IMConfig, sync json.RawMessage) imUses {
	if !enabled {
		return imUses{}
	}
	return imUses{Login: cfg.LoginEnabled(), Directory: syncEnabled(sync), Notify: cfg.Messaging}
}

// applyIMUse 打开或关闭一项用途，返回新的 enabled 与同步设置（cfg 原地修改）。纯函数，便于单测。
func applyIMUse(kind string, enabled bool, cfg *IMConfig, sync *OrgSyncConfig, use string, on bool) (bool, *OrgSyncConfig, error) {
	switch use {
	case AppUseLogin, AppUseDirectory, AppUseNotify:
	default:
		return enabled, sync, validation("use", reasonInvalid, "只能开关登录、通讯录同步与消息通知；连接器与机器人在各自页面设置")
	}
	yes, no := true, false
	if !enabled {
		// 未启用时已有设置都不算数：先全部归零，避免开一项顺带打开别的
		cfg.QRLogin, cfg.InAppLogin, cfg.Messaging = &no, &no, false
		if sync != nil {
			s := *sync
			s.Enabled = false
			sync = &s
		}
	}
	switch use {
	case AppUseLogin:
		if on {
			if !cfg.LoginEnabled() {
				cfg.InAppLogin = &yes
			}
			cfg.QRLogin = &yes
		} else {
			cfg.QRLogin, cfg.InAppLogin = &no, &no
		}
	case AppUseDirectory:
		if sync == nil {
			if !on {
				break
			}
			sync = &OrgSyncConfig{Provider: kind}
		} else {
			s := *sync
			sync = &s
		}
		sync.Enabled = on
	case AppUseNotify:
		cfg.Messaging = on
	}
	enabled = cfg.LoginEnabled() || cfg.Messaging || (sync != nil && sync.Enabled)
	return enabled, sync, nil
}

// loginIdP 是 "还剩哪些登录方式" 判定用的一条启用的身份源。
type loginIdP struct {
	Kind   string
	Config json.RawMessage
}

// offersLogin 报告启用的身份源是否提供登录（IM 类型要开着扫码或客户端内免登）。
func (l loginIdP) offersLogin() bool {
	switch {
	case l.Kind == IdPKindOIDC || l.Kind == IdPKindLDAP:
		return true
	case IsIMKind(l.Kind):
		var c IMConfig
		return json.Unmarshal(l.Config, &c) == nil && c.LoginEnabled()
	}
	return false
}

// loginRemains 报告去掉某个登录方式后是否还有可用的登录方式：有本地密码的账号，或其他提供登录的启用身份源。
func loginRemains(others []loginIdP, localPassword bool) bool {
	if localPassword {
		return true
	}
	for _, o := range others {
		if o.offersLogin() {
			return true
		}
	}
	return false
}

// otherLoginIdPs 列出除 self 以外的启用身份源（self 为 uuid.Nil 时列出全部）。
func otherLoginIdPs(ctx context.Context, tx pgx.Tx, self uuid.UUID) ([]loginIdP, error) {
	rows, err := tx.Query(ctx, idpQ("login_other_idps"), self)
	if err != nil {
		return nil, fmt.Errorf("检查其他登录方式: %w", err)
	}
	defer rows.Close()
	var others []loginIdP
	for rows.Next() {
		var l loginIdP
		if err := rows.Scan(&l.Kind, &l.Config); err != nil {
			return nil, err
		}
		others = append(others, l)
	}
	return others, rows.Err()
}

// ensureOtherLoginTx 在关闭 / 删除身份源 self 的登录前调用：没有其他可用的登录方式时返回冲突。
// 账号密码只在开关开着、且有带密码的在用账号时算作可用（ADR-423）。
func ensureOtherLoginTx(ctx context.Context, tx pgx.Tx, self uuid.UUID) error {
	var local bool
	if err := tx.QueryRow(ctx, idpQ("login_local_password")).Scan(&local); err != nil {
		return fmt.Errorf("检查本地密码账号: %w", err)
	}
	if local {
		on, err := PasswordLoginOn(ctx, tx)
		if err != nil {
			return err
		}
		local = on
	}
	others, err := otherLoginIdPs(ctx, tx, self)
	if err != nil {
		return err
	}
	if loginRemains(others, local) {
		return nil
	}
	e := contract.Errorf(contract.CodeConflict, "这是最后一个可用的登录方式，关闭后所有人都无法登录")
	e.Hint = "请先开启另一种登录方式（账号密码、其他企业应用的扫码登录或单点登录），再关闭它"
	return e
}

// idpLoginOffered 报告身份源当前是否提供登录（enabled 且类型提供登录）。
func idpLoginOffered(o *idpOut) bool {
	return o.Enabled && loginIdP{Kind: o.Kind, Config: o.Config}.offersLogin()
}

func (s *Service) enterpriseAppSetUse(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Kind string `json:"kind"`
		Use  string `json:"use"`
		On   bool   `json:"on"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if !IsIMKind(in.Kind) {
		return nil, validation("kind", reasonInvalid, "公众号只用于连接器与机器人，没有登录、通讯录与通知用途")
	}
	title := enterpriseAppTitle(in.Kind)
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		idps, err := loadAppIdPs(ctx, tx)
		if err != nil {
			return nil, err
		}
		a := idps[in.Kind]
		if !a.configured() {
			return nil, validation("secret", reasonInvalid, "请先填写"+title+"的应用凭据（应用 ID 与 Secret）")
		}
		cur, err := loadIdP(ctx, tx, a.ID, true)
		if err != nil {
			return nil, err
		}
		var cfg IMConfig
		if err := json.Unmarshal(cur.Config, &cfg); err != nil {
			return nil, fmt.Errorf("解析身份源配置: %w", err)
		}
		var sync *OrgSyncConfig
		if len(cur.Sync) > 0 && string(cur.Sync) != "null" {
			sync = &OrgSyncConfig{}
			if err := json.Unmarshal(cur.Sync, sync); err != nil {
				return nil, fmt.Errorf("解析组织同步设置: %w", err)
			}
		}
		if in.Use == AppUseLogin && !in.On && idpLoginOffered(cur) {
			if err := ensureOtherLoginTx(ctx, tx, cur.ID); err != nil {
				return nil, err
			}
		}
		enabled, sync, err := applyIMUse(in.Kind, cur.Enabled, &cfg, sync, in.Use, in.On)
		if err != nil {
			return nil, err
		}
		rawCfg, _ := json.Marshal(cfg)
		norm, err := normalizeIdPConfig(in.Kind, rawCfg)
		if err != nil {
			return nil, useConfigError(in.Kind, err)
		}
		var rawSync json.RawMessage
		if sync != nil {
			b, _ := json.Marshal(sync)
			if rawSync, err = normalizeSync(in.Kind, b); err != nil {
				return nil, err
			}
			if err := checkSyncProviderUnique(ctx, tx, cur.ID, rawSync); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, idpQ("idp_set_use"), cur.ID, enabled, []byte(norm), nullJSON(rawSync)); err != nil {
			return nil, fmt.Errorf("保存用途开关: %w", err)
		}
		if err := notifyIdPChanged(ctx, tx, cur.ID); err != nil {
			return nil, err
		}
		v, err := s.enterpriseAppViewOf(ctx, tx, in.Kind)
		if err != nil {
			return nil, err
		}
		sum := map[string]any{"kind": in.Kind, "use": in.Use, "on": in.On}
		return &outcome{Value: v, Ident: sum, Summary: sum}, nil
	})
}

// useConfigError 把配置校验失败转成卡片上的业务提示（如钉钉开启通知需要 AgentId）。
func useConfigError(kind string, err error) error {
	var ce *contract.Error
	if !errors.As(err, &ce) {
		return err
	}
	if kind == IdPKindDingTalk {
		return validation("agentId", reasonInvalid, "开启消息通知前，请先在凭据里填写钉钉应用的 AgentId")
	}
	return validation("kind", reasonInvalid, "企业应用设置不完整，请先编辑凭据："+ce.Message)
}
