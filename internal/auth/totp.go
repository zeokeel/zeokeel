package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/crypto"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// TOTP 注册与恢复码（第 9.2.1、9.2.4 节）。
const (
	// DefaultTOTPKeyID 是加密 TOTP 种子的 DEK（第 4.4 节：dek_platform_secrets，与 platform.EncryptSecret 一致）。
	DefaultTOTPKeyID = "dek_platform_secrets"
	// RecoveryCodeCount 是每次生成的恢复码数量；每个恢复码只能使用一次。
	RecoveryCodeCount = 10
	enrollTTL         = 10 * time.Minute
)

// totpIssuer 是认证器 App 中显示的品牌名（来自 brand/brand.json）。
var totpIssuer = brand.TOTPIssuer

// totpEnrollPurpose 是 TOTP 注册令牌（待确认的种子）的签名用途标签。
const totpEnrollPurpose crypto.Purpose = "totp_enroll"

// totpData 是 users.totp_secret 解密后的内容：种子与恢复码的 SHA-256。
// 早期格式只有 Base32 种子（无恢复码），读取时兼容。
type totpData struct {
	V        int      `json:"v"`
	Secret   string   `json:"secret"`
	Recovery []string `json:"recovery,omitempty"`
}

func parseTOTPData(plain []byte) totpData {
	var d totpData
	if len(plain) > 0 && plain[0] == '{' && json.Unmarshal(plain, &d) == nil && d.Secret != "" {
		return d
	}
	return totpData{V: 1, Secret: string(plain)}
}

func (s *Service) encryptTOTP(d totpData) (string, error) {
	d.V = 1
	b, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	return s.o.Keyring.Encrypt(s.o.TOTPKeyID, b)
}

func (s *Service) decryptTOTP(enc string) (totpData, error) {
	if s.o.Keyring == nil {
		return totpData{}, errors.New("未配置 Keyring")
	}
	plain, err := s.o.Keyring.Decrypt(enc)
	if err != nil {
		return totpData{}, err
	}
	return parseTOTPData(plain), nil
}

var recoveryAlphabet = base32.NewEncoding("abcdefghijkmnpqrstuvwxyz23456789").WithPadding(base32.NoPadding)

// newRecoveryCodes 生成恢复码（形如 "abcde-fghij"，50 位随机数），返回明文与 SHA-256。
func newRecoveryCodes() (plain, hashes []string, err error) {
	for range RecoveryCodeCount {
		b := make([]byte, 7)
		if _, err := rand.Read(b); err != nil {
			return nil, nil, err
		}
		c := recoveryAlphabet.EncodeToString(b)[:10]
		plain = append(plain, c[:5]+"-"+c[5:])
		hashes = append(hashes, hashRecovery(c))
	}
	return plain, hashes, nil
}

func normalizeRecovery(code string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '-' || r == ' ':
			return -1
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return r
	}, code)
}

func hashRecovery(code string) string {
	sum := sha256.Sum256([]byte("zeokeel-recovery:" + normalizeRecovery(code)))
	return hex.EncodeToString(sum[:])
}

func validateTOTP(secret, code string, now time.Time) bool {
	ok, err := totp.ValidateCustom(strings.TrimSpace(code), secret, now, totp.ValidateOpts{
		Period: 30, Skew: 1, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1,
	})
	return err == nil && ok
}

// totpStep 返回验证码匹配的时间步（Unix 秒 / 30，允许前后各 1 步）；不匹配时 ok 为 false。
func totpStep(secret, code string, now time.Time) (step int64, ok bool) {
	code = strings.TrimSpace(code)
	opts := totp.ValidateOpts{Period: 30, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1}
	for _, off := range []int64{0, -1, 1} {
		at := now.Add(time.Duration(off) * 30 * time.Second)
		want, err := totp.GenerateCodeCustom(secret, at, opts)
		if err == nil && subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 {
			return at.Unix() / 30, true
		}
	}
	return 0, false
}

// checkSecondFactor 校验 TOTP 验证码或恢复码（二选一）。恢复码成功时从 totp_secret 中删除（只能使用一次）。
func (s *Service) checkSecondFactor(ctx context.Context, u *userRow, code, recovery string) bool {
	if code == "" && recovery == "" {
		return false
	}
	d, err := s.decryptTOTP(u.totpEnc)
	if err != nil {
		s.o.Logger.ErrorContext(ctx, "解密 TOTP 种子失败", "user", u.id, "err", err)
		return false
	}
	if code != "" {
		step, ok := totpStep(d.Secret, code, s.now())
		if !ok {
			return false
		}
		// 每个时间步只能用一次（ADR-523）：截获或旁观到的验证码在有效期内也不能再次登录
		used := false
		err := s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, q("use_totp_step"), u.id, step)
			used = err == nil && tag.RowsAffected() == 1
			return err
		})
		if err != nil {
			s.o.Logger.ErrorContext(ctx, "登记 TOTP 时间步失败", "user", u.id, "err", err)
			return false
		}
		return used
	}
	h := hashRecovery(recovery)
	ok := false
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// 在锁定的行上重新读取，防止并发使用同一恢复码。
		var enc string
		if err := tx.QueryRow(ctx, q("lock_totp"), u.id).Scan(&enc); err != nil {
			return err
		}
		d, err := s.decryptTOTP(enc)
		if err != nil {
			return err
		}
		for i, r := range d.Recovery {
			if subtle.ConstantTimeCompare([]byte(r), []byte(h)) == 1 {
				d.Recovery = append(d.Recovery[:i:i], d.Recovery[i+1:]...)
				ok = true
				break
			}
		}
		if !ok {
			return nil
		}
		enc, err = s.encryptTOTP(d)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, q("set_totp"), u.id, enc, s.now())
		return err
	})
	if err != nil {
		s.o.Logger.ErrorContext(ctx, "校验恢复码失败", "user", u.id, "err", err)
		return false
	}
	return ok
}

// requireRecentAuth 要求浏览器会话且 auth_time 在 reauth_window 内（第 9.2.4 节：修改本人 TOTP 等安全设置）。
// 超出时返回 403 forbidden，details.reauthRequired = true（前端引导重新认证）。
func (s *Service) requireRecentAuth(w http.ResponseWriter, r *http.Request) (*sessionRow, bool) {
	if !s.checkOrigin(w, r) {
		return nil, false
	}
	sess, err := s.lookupSession(r)
	if err != nil {
		writeErr(w, contract.AsError(err))
		return nil, false
	}
	if s.now().Sub(sess.authTime) > s.o.ReauthWindow {
		e := contract.Errorf(contract.CodeForbidden, "该操作需要重新认证")
		e.Details = map[string]any{"reauthRequired": true}
		writeErr(w, e)
		return nil, false
	}
	return sess, true
}

type enrollState struct {
	UserID  string `json:"u"`
	Secret  string `json:"s"`
	Expires int64  `json:"e"`
}

func (s *Service) signEnroll(st enrollState) string {
	b, _ := json.Marshal(st)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(s.o.Signer.Sign(totpEnrollPurpose, b))
}

func (s *Service) verifyEnroll(tok string, userID uuid.UUID) (enrollState, bool) {
	p, m, ok := strings.Cut(tok, ".")
	if !ok {
		return enrollState{}, false
	}
	b, err1 := base64.RawURLEncoding.DecodeString(p)
	mac, err2 := base64.RawURLEncoding.DecodeString(m)
	if err1 != nil || err2 != nil || !s.o.Signer.Verify(totpEnrollPurpose, b, mac) {
		return enrollState{}, false
	}
	var st enrollState
	if json.Unmarshal(b, &st) != nil || st.Expires <= s.now().Unix() || st.UserID != userID.String() || st.Secret == "" {
		return enrollState{}, false
	}
	return st, true
}

// handleTOTPSetup：POST /auth/totp/setup。生成新的种子（尚未启用），返回种子、otpauth URL 与注册令牌（签名，10 分钟）。
func (s *Service) handleTOTPSetup(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireRecentAuth(w, r)
	if !ok {
		return
	}
	u, _, err := s.loadUser(r.Context(), sess.userID)
	if err != nil || u == nil {
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法设置"))
		return
	}
	if u.totpEnc != "" {
		writeErr(w, contract.Errorf(contract.CodeConflict, "已启用 TOTP，请先停用"))
		return
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: totpIssuer, AccountName: u.username, Period: 30, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
	if err != nil {
		writeErr(w, contract.Errorf(contract.CodeInternal, "生成 TOTP 种子失败"))
		return
	}
	tok := s.signEnroll(enrollState{UserID: u.id.String(), Secret: key.Secret(), Expires: s.now().Add(enrollTTL).Unix()})
	writeJSON(w, http.StatusOK, map[string]any{"secret": key.Secret(), "otpauthUrl": key.URL(), "enrollToken": tok})
}

// handleTOTPEnable：POST /auth/totp/enable {enrollToken, code}。验证码正确后启用，返回恢复码（只显示一次）。
func (s *Service) handleTOTPEnable(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireRecentAuth(w, r)
	if !ok {
		return
	}
	var in struct {
		EnrollToken string `json:"enrollToken"`
		Code        string `json:"code"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, contract.Errorf(contract.CodeInvalidInput, "请求格式错误"))
		return
	}
	st, ok := s.verifyEnroll(in.EnrollToken, sess.userID)
	if !ok {
		writeErr(w, contract.Errorf(contract.CodeInvalidInput, "注册令牌无效或已过期，请重新开始"))
		return
	}
	if !validateTOTP(st.Secret, in.Code, s.now()) {
		writeErr(w, contract.Errorf(contract.CodeValidationFailed, "验证码错误"))
		return
	}
	codes, hashes, err := newRecoveryCodes()
	if err != nil {
		writeErr(w, contract.Errorf(contract.CodeInternal, "生成恢复码失败"))
		return
	}
	enc, err := s.encryptTOTP(totpData{Secret: st.Secret, Recovery: hashes})
	if err != nil {
		s.o.Logger.ErrorContext(r.Context(), "加密 TOTP 种子失败", "err", err)
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法启用"))
		return
	}
	conflict := false
	err = s.tx(r.Context(), func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, q("enable_totp"), sess.userID, enc, s.now())
		conflict = err == nil && tag.RowsAffected() == 0
		return err
	})
	switch {
	case err != nil:
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法启用"))
	case conflict:
		writeErr(w, contract.Errorf(contract.CodeConflict, "已启用 TOTP"))
	default:
		writeJSON(w, http.StatusOK, map[string]any{"recoveryCodes": codes})
	}
}

// handleTOTPDisable：POST /auth/totp/disable，停用 TOTP（同时删除恢复码）。
func (s *Service) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireRecentAuth(w, r)
	if !ok {
		return
	}
	err := s.tx(r.Context(), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q("disable_totp"), sess.userID, s.now())
		return err
	})
	if err != nil {
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法停用"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleRecoveryCodes：POST /auth/totp/recovery-codes，重新生成恢复码（旧码全部失效）。
func (s *Service) handleRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.requireRecentAuth(w, r)
	if !ok {
		return
	}
	codes, hashes, err := newRecoveryCodes()
	if err != nil {
		writeErr(w, contract.Errorf(contract.CodeInternal, "生成恢复码失败"))
		return
	}
	enabled := true
	err = s.tx(r.Context(), func(ctx context.Context, tx pgx.Tx) error {
		var enc string
		err := tx.QueryRow(ctx, q("lock_totp"), sess.userID).Scan(&enc)
		if err != nil {
			return err
		}
		if enc == "" {
			enabled = false
			return nil
		}
		d, err := s.decryptTOTP(enc)
		if err != nil {
			return err
		}
		d.Recovery = hashes
		if enc, err = s.encryptTOTP(d); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, q("set_totp"), sess.userID, enc, s.now())
		return err
	})
	switch {
	case err != nil:
		s.o.Logger.ErrorContext(r.Context(), "重新生成恢复码失败", "err", err)
		writeErr(w, contract.Errorf(contract.CodeUnavailable, "暂时无法生成恢复码"))
	case !enabled:
		writeErr(w, contract.Errorf(contract.CodeConflict, "未启用 TOTP"))
	default:
		writeJSON(w, http.StatusOK, map[string]any{"recoveryCodes": codes})
	}
}
