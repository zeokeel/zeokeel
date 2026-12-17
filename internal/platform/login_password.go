package platform

// 账号密码登录开关（第 9.1.3 节，ADR-423）：登录方式页上的 "账号密码" 一行。关闭后登录页不显示账号密码表单、
// 后端拒绝账号密码登录（LDAP 目录账号不受影响）；关闭前必须有其他可用的登录方式。运维命令 zeokeel user reset-password
// 会重新打开它，作为所有登录方式都不可用时的兜底。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// SettingPasswordLogin 是账号密码登录开关（布尔；未设置 = 开启）。只能经 platform.login.password.set 修改。
const SettingPasswordLogin = "auth.password_login"

// PasswordLoginOn 读取账号密码登录开关；未设置或值无法解析时视为开启（不因配置问题把所有人锁在门外）。
func PasswordLoginOn(ctx context.Context, q store.DBTX) (bool, error) {
	raw, err := store.GetSetting(ctx, q, SettingPasswordLogin)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return true, err
	}
	var on bool
	if json.Unmarshal(raw, &on) != nil {
		return true, nil
	}
	return on, nil
}

// SetPasswordLogin 写入账号密码登录开关（不做 "还剩登录方式" 检查；运维命令兜底也用它）。
func SetPasswordLogin(ctx context.Context, q store.DBTX, on bool, by string, now time.Time) error {
	if err := store.PutSetting(ctx, q, SettingPasswordLogin, on, by, now); err != nil {
		return fmt.Errorf("写入账号密码登录开关: %w", err)
	}
	return nil
}

func (s *Service) loginPasswordSpecs() []contract.CapabilitySpec {
	out := outSchema(`"on":{"type":"boolean"},"accounts":{"type":"integer"},`+
		`"canTurnOff":{"type":"boolean","description":"还有其他可用的登录方式，可以关闭账号密码登录"}`,
		"on", "accounts", "canTurnOff")
	get := querySpec("platform.login.password.get", "账号密码登录",
		"读取账号密码登录是否开启、有密码可以用账号密码登录的在用账号数，以及现在能否关闭（还有其他可用的登录方式）。",
		"", out, s.loginPasswordGet,
		ex("账号密码登录", `{}`, ""))
	uiOnly(&get)
	set := mutationSpec("platform.login.password.set", "开关账号密码登录",
		"打开或关闭账号密码登录。关闭后登录页不再显示账号密码表单（LDAP 目录账号不受影响）；"+
			"没有其他可用的登录方式（企业微信 / 钉钉 / 飞书扫码登录、单点登录或 LDAP）时不能关闭（conflict）。",
		contract.RiskHigh, true, prop("on", `{"type":"boolean"}`), out, []string{"on"}, s.loginPasswordSet,
		ex("关闭账号密码登录", `{"on":false}`, ""))
	set.Confirm = contract.ConfirmNone
	uiOnly(&set)
	return []contract.CapabilitySpec{get, set}
}

func loginPasswordView(ctx context.Context, tx pgx.Tx) (map[string]any, error) {
	on, err := PasswordLoginOn(ctx, tx)
	if err != nil {
		return nil, err
	}
	var n int
	if err := tx.QueryRow(ctx, idpQ("password_accounts")).Scan(&n); err != nil {
		return nil, fmt.Errorf("统计有密码的账号: %w", err)
	}
	// 能否关闭与 loginPasswordSet 的检查同一口径：页面据此直接说明 "不能关闭"，不先问 "确定关闭吗"
	others, err := otherLoginIdPs(ctx, tx, uuid.Nil)
	if err != nil {
		return nil, err
	}
	return map[string]any{"on": on, "accounts": n, "canTurnOff": loginRemains(others, false)}, nil
}

func (s *Service) loginPasswordGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var v map[string]any
	err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) (err error) {
		v, err = loginPasswordView(ctx, tx)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result(v), nil
}

func (s *Service) loginPasswordSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		On bool `json:"on"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if !in.On {
			others, err := otherLoginIdPs(ctx, tx, uuid.Nil)
			if err != nil {
				return nil, err
			}
			if !loginRemains(others, false) {
				e := contract.Errorf(contract.CodeConflict, "账号密码是最后一个可用的登录方式，关闭后所有人都无法登录")
				e.Hint = "请先开启飞书、钉钉、企业微信扫码登录，或单点登录、LDAP，再关闭账号密码登录"
				return nil, e
			}
		}
		if err := SetPasswordLogin(ctx, tx, in.On, c.Principal.UserID.String(), s.d.Now()); err != nil {
			return nil, err
		}
		v, err := loginPasswordView(ctx, tx)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: v, Ident: v, Summary: v}, nil
	})
}
