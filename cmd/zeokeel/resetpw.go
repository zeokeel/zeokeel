package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/auth"
	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/oauth"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/store"
)

// runResetPassword 执行 zeokeel user reset-password（第 15.2 节）：以 zeokeel_admin 连接，新密码来自 --password-file
// 或交互输入两次；按平台密码策略校验后以 argon2id 哈希写入，清除登录失败计数与锁定，吊销该用户的全部会话与刷新令牌。
func runResetPassword(ctx context.Context, d *deps, admin adminConnFlags, username, passwordFile string) error {
	in := d.stdin
	if in == nil {
		in = os.Stdin
	}
	r := bufio.NewReader(in)
	interactive := isInteractive(in)
	cc, err := admin.connConfig(in, r, d.stderr, interactive)
	if err != nil {
		return err
	}
	password, err := newPassword(in, r, d, passwordFile, interactive)
	if err != nil {
		return err
	}
	conn, err := pgx.ConnectConfig(ctx, cc)
	if err != nil {
		return fmt.Errorf("以 zeokeel_admin 连接数据库: %w", err)
	}
	defer conn.Close(context.Background())
	name, err := resetUserPassword(ctx, conn, username, password, time.Now())
	if err != nil {
		return err
	}
	fmt.Fprintf(d.stdout, "已重置用户 %s 的密码，并吊销其全部会话与令牌；账号密码登录已开启\n", name)
	return nil
}

func newPassword(in io.Reader, r *bufio.Reader, d *deps, file string, interactive bool) (string, error) {
	if file != "" {
		v, err := config.ReadSecretFile(file)
		if err != nil {
			return "", fmt.Errorf("读取新密码文件: %w", err)
		}
		return v, nil
	}
	if !interactive {
		return "", errors.New("非交互环境需要 --password-file（新密码）")
	}
	p1, err := promptSecret(in, r, d.stderr, "新密码：")
	if err != nil {
		return "", err
	}
	p2, err := promptSecret(in, r, d.stderr, "再次输入新密码：")
	if err != nil {
		return "", err
	}
	if p1 != p2 {
		return "", errors.New("两次输入的密码不一致")
	}
	return p1, nil
}

// resetUserPassword 在一个事务中（zeokeel_admin → zeokeel_platform_owner）完成重置，返回规范化的用户名。
func resetUserPassword(ctx context.Context, db store.Beginner, username, password string, now time.Time) (string, error) {
	name := strings.ToLower(strings.TrimSpace(username))
	err := store.MigratorTx(ctx, db, store.MigratorTxOptions{Role: store.RolePlatformOwner}, func(ctx context.Context, tx pgx.Tx) error {
		var id string
		var isService bool
		err := tx.QueryRow(ctx, `SELECT id::text, is_service FROM platform.users WHERE username = $1 FOR UPDATE`, name).Scan(&id, &isService)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("用户 %s 不存在", name)
		}
		if err != nil {
			return fmt.Errorf("读取用户: %w", err)
		}
		if isService || id == store.SystemUserID {
			return fmt.Errorf("用户 %s 是服务账号或系统用户，不能设置密码", name)
		}
		pol, err := passwordPolicy(ctx, tx)
		if err != nil {
			return err
		}
		if err := auth.ValidatePassword(name, password, pol); err != nil {
			return err
		}
		h, err := crypto.HashPassword(password)
		if err != nil {
			return fmt.Errorf("计算密码哈希: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE platform.users SET password_hash = $2, updated_at = $3 WHERE id = $1`, id, h, now); err != nil {
			return fmt.Errorf("更新密码: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM platform.login_failure WHERE key = $1`, auth.LoginFailureKey(name)); err != nil {
			return fmt.Errorf("清除登录失败计数: %w", err)
		}
		if err := auth.RevokeUserSessions(ctx, tx, id); err != nil {
			return err
		}
		// 兜底（ADR-423）：账号密码登录被关闭、其他登录方式又都不可用时，重置密码同时重新打开账号密码登录
		if err := platform.SetPasswordLogin(ctx, tx, true, id, now); err != nil {
			return err
		}
		return oauth.RevokeUserGrants(ctx, tx, id, now)
	})
	return name, err
}

// passwordPolicy 读取平台设置 security.password_policy（与 platform.user.reset_password 相同的键 minLength）。
func passwordPolicy(ctx context.Context, tx pgx.Tx) (auth.PasswordPolicy, error) {
	raw, err := store.GetSetting(ctx, tx, "security.password_policy")
	if errors.Is(err, store.ErrNotFound) {
		return auth.PasswordPolicy{}, nil
	}
	if err != nil {
		return auth.PasswordPolicy{}, err
	}
	var p struct {
		MinLength int `json:"minLength"`
	}
	_ = json.Unmarshal(raw, &p)
	return auth.PasswordPolicy{MinLength: p.MinLength}, nil
}
