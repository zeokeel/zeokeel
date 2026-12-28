package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// externalUser 是上游 IdP（OIDC / LDAP）认证成功后得到的身份。
type externalUser struct {
	Subject       string
	Username      string
	Email         string
	EmailVerified bool
	Name          string
	// IMUserID 是 IM 内的用户 ID（IM 登录时给出，写入 user_identity.im_user_id，ADR-084）。
	IMUserID string
}

// errNotAllowed 表示外部身份不能映射为可登录的平台用户（仅允许已存在的用户、用户停用、服务用户等）。
var errNotAllowed = errors.New("该账号不允许登录")

// resolveExternal 把外部身份映射为平台用户（第 9.1 节）：
//  1. 已关联（user_identity 中有 (idp_id, sub)）的身份始终按 sub 映射；
//  2. 否则按配置依次尝试按 email（要求 email_verified，小写比较）、按用户名关联已有账号——system 用户与服务用户、
//     已停用的用户、以及在该 IdP 中已关联了其他 sub 的账号都不关联；
//  3. 仍未关联时，ExistingUsersOnly 则拒绝，否则自动创建用户。
//
// 映射到的用户必须 status = 'active' 且不是服务用户。登录时同步显示名（第 9.4 节）。
func (s *Service) resolveExternal(ctx context.Context, idp *idpRow, rules LinkRules, ext externalUser) (*userRow, error) {
	if ext.Subject == "" {
		return nil, errors.New("外部身份缺少 subject")
	}
	var u *userRow
	err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var uid uuid.UUID
		err := tx.QueryRow(ctx, q("identity_user"), idp.id, ext.Subject).Scan(&uid)
		switch {
		case err == nil:
		case errors.Is(err, pgx.ErrNoRows):
			uid, err = s.linkOrCreate(ctx, tx, idp, rules, ext)
			if err != nil {
				return err
			}
		default:
			return err
		}
		if ext.IMUserID != "" {
			if _, err := tx.Exec(ctx, q("identity_set_im_user"), idp.id, ext.Subject, ext.IMUserID); err != nil {
				return fmt.Errorf("写入 IM 用户 ID: %w", err)
			}
		}
		row := &userRow{id: uid}
		if err := tx.QueryRow(ctx, q("user_by_id"), uid).Scan(&row.username, &row.status, &row.service, &row.pwHash, &row.totpEnc); err != nil {
			return err
		}
		if row.status != "active" || row.service {
			return errNotAllowed
		}
		if name := strings.TrimSpace(ext.Name); name != "" {
			if _, err := tx.Exec(ctx, q("sync_display_name"), uid, name, s.now()); err != nil {
				return err
			}
		}
		u = row
		return nil
	})
	return u, err
}

// linkOrCreate 在 tx 中按规则关联或创建用户，并写入 user_identity。
func (s *Service) linkOrCreate(ctx context.Context, tx pgx.Tx, idp *idpRow, rules LinkRules, ext externalUser) (uuid.UUID, error) {
	try := func(query, arg string) (uuid.UUID, bool, error) {
		var id uuid.UUID
		var status string
		var service, linked bool
		err := tx.QueryRow(ctx, q(query), arg, idp.id).Scan(&id, &status, &service, &linked)
		if errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, false, nil
		}
		if err != nil {
			return uuid.Nil, false, err
		}
		if service || status != "active" {
			return uuid.Nil, false, errNotAllowed
		}
		return id, !linked, nil
	}
	email := strings.ToLower(strings.TrimSpace(ext.Email))
	username := strings.ToLower(strings.TrimSpace(ext.Username))
	var uid uuid.UUID
	var ok bool
	var err error
	if rules.LinkEmail && ext.EmailVerified && email != "" {
		if uid, ok, err = try("user_for_link_email", email); err != nil {
			return uuid.Nil, err
		}
	}
	if !ok && rules.LinkUsername && username != "" {
		if uid, ok, err = try("user_for_link_username", username); err != nil {
			return uuid.Nil, err
		}
	}
	if !ok {
		if rules.ExistingUsersOnly {
			return uuid.Nil, errNotAllowed
		}
		if uid, err = s.createExternalUser(ctx, tx, idp, ext, email, username); err != nil {
			return uuid.Nil, err
		}
	}
	if _, err := tx.Exec(ctx, q("insert_identity"), idp.id, ext.Subject, uid); err != nil {
		return uuid.Nil, fmt.Errorf("写入外部身份: %w", err)
	}
	return uid, nil
}

// createExternalUser 自动创建用户：用户名优先取 IdP 提供的（合法且未占用），其次取已验证邮箱的 @ 前部分，
// 否则生成 "<idp 前缀>_<sub 摘要>"；
// email 只在已验证且未被占用时写入。
func (s *Service) createExternalUser(ctx context.Context, tx pgx.Tx, idp *idpRow, ext externalUser, email, username string) (uuid.UUID, error) {
	var emailArg *string
	if ext.EmailVerified && email != "" {
		var taken bool
		if err := tx.QueryRow(ctx, q("email_taken"), email).Scan(&taken); err != nil {
			return uuid.Nil, err
		}
		if !taken {
			emailArg = &email
		}
	}
	sum := sha256.Sum256([]byte(idp.id.String() + "\x00" + ext.Subject))
	digest := hex.EncodeToString(sum[:])
	var candidates []string
	if usernameRE.MatchString(username) && !reservedUsername(username) {
		candidates = append(candidates, username)
	}
	// IdP 没给用户名（或已占用）时取已验证邮箱的 @ 前部分，管理员更容易辨认（ADR-550）
	if local, _, ok := strings.Cut(strings.ToLower(email), "@"); ok && ext.EmailVerified && local != username &&
		usernameRE.MatchString(local) && !reservedUsername(local) {
		candidates = append(candidates, local)
	}
	base := idp.kind + "_" + digest[:12]
	candidates = append(candidates, base, base+digest[12:16])
	display := strings.TrimSpace(ext.Name)
	id := uuid.Must(uuid.NewV7())
	now := s.now()
	for _, cand := range candidates {
		if display == "" {
			display = cand
		}
		tag, err := tx.Exec(ctx, q("insert_external_user"), id, cand, display, emailArg, now)
		if err != nil {
			return uuid.Nil, fmt.Errorf("创建用户: %w", err)
		}
		if tag.RowsAffected() == 1 {
			s.o.Logger.InfoContext(ctx, "首次登录自动创建用户", "idp", idp.id, "user", id, "username", cand)
			return id, nil
		}
	}
	return uuid.Nil, errors.New("无法为外部身份生成不冲突的用户名")
}

// reservedUsername：保留用户名（第 00 章）不能由外部身份创建。
func reservedUsername(u string) bool { return u == "system" }
