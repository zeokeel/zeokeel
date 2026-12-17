package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

// fieldError 返回单个字段的 validation_failed（422）。
func fieldError(field, reason, msg string) *contract.Error {
	e := contract.Errorf(contract.CodeValidationFailed, "%s", msg)
	e.FieldErrors = []contract.FieldError{{Field: field, Reason: reason, Message: msg}}
	return e
}

// minPasswordLength 读取平台密码策略（security.password_policy 的 minLength，只能提高默认的 10 位；
// 与 platform.user.reset_password 一致）。
func minPasswordLength(ctx context.Context, tx pgx.Tx) (int, error) {
	n := DefaultMinPasswordLength
	raw, err := store.GetSetting(ctx, tx, SettingPasswordPolicy)
	if errors.Is(err, store.ErrNotFound) {
		return n, nil
	}
	if err != nil {
		return 0, err
	}
	var pol struct {
		MinLength int `json:"minLength"`
	}
	if json.Unmarshal(raw, &pol) == nil && pol.MinLength > n {
		n = pol.MinLength
	}
	return n, nil
}

// handlePasswordChange：POST /auth/password，修改本人密码（第 9.2.1 节，ADR-120）。
// 请求 {currentPassword, newPassword}：当前密码即本次的重新认证（错误计入登录失败计数）；
// 新密码按平台密码策略校验；成功后删除本人的其他会话，当前会话保留并刷新认证时间。
// 没有本地密码的账号（单点登录、目录账号）返回 409。
func (s *Service) handlePasswordChange(w http.ResponseWriter, r *http.Request) {
	if !s.checkOrigin(w, r) {
		return
	}
	sess, err := s.lookupSession(r)
	if err != nil {
		writeErr(w, contract.AsError(err))
		return
	}
	var in struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, contract.Errorf(contract.CodeInvalidInput, "请求格式错误"))
		return
	}
	ctx := r.Context()
	u, isLocked, err := s.loadUser(ctx, sess.userID)
	if err != nil || u == nil {
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法修改密码"))
		return
	}
	if u.pwHash == "" || u.service {
		writeErr(w, contract.Errorf(contract.CodeConflict, "你的账号由单点登录或企业目录管理，请在原系统中修改密码"))
		return
	}
	if isLocked || !s.checkPassword(u, in.CurrentPassword) {
		if !isLocked {
			s.recordFailure(ctx, u.username)
		}
		writeErr(w, fieldError("currentPassword", "invalid", "当前密码不正确"))
		return
	}
	var verr *contract.Error
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		minLen, err := minPasswordLength(ctx, tx)
		if err != nil {
			return err
		}
		switch {
		case utf8.RuneCountInString(in.NewPassword) < minLen:
			verr = fieldError("newPassword", "too_short", "新密码至少需要 "+strconv.Itoa(minLen)+" 位")
			return nil
		case strings.EqualFold(in.NewPassword, u.username):
			verr = fieldError("newPassword", "invalid", "新密码不得与用户名相同")
			return nil
		}
		h, err := crypto.HashPassword(in.NewPassword)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, q("rehash_password"), u.id, h, s.now()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, q("delete_other_sessions"), u.id, sess.idHash); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, q("clear_failures"), failureKey(u.username)); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, q("reauth_session"), sess.idHash, s.now(), sess.authMethods)
		return err
	})
	s.forgetUserSessions(u.id) // 密码已改、其他会话已删除：丢弃该用户的会话缓存（ADR-251）
	if verr != nil {
		writeErr(w, verr)
		return
	}
	if err != nil {
		s.o.Logger.WarnContext(ctx, "修改密码失败", "user", u.id, "err", err)
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法修改密码"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
