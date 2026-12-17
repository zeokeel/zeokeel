package auth

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

// PasswordPolicy 是密码策略（platform.setting 键 security.password_policy，第 9.2.1 节）。
type PasswordPolicy struct {
	MinLength int `json:"min_length"` // 默认 10
}

// DefaultMinPasswordLength 是默认的最短密码长度。
const DefaultMinPasswordLength = 10

// ValidatePassword 校验密码策略：长度不少于 MinLength（字符数）；不得与用户名相同（忽略大小写）。不强制定期更换。
func ValidatePassword(username, password string, p PasswordPolicy) error {
	minLen := p.MinLength
	if minLen <= 0 {
		minLen = DefaultMinPasswordLength
	}
	if utf8.RuneCountInString(password) < minLen {
		return fmt.Errorf("密码至少需要 %d 位", minLen)
	}
	if strings.EqualFold(password, username) {
		return errors.New("密码不得与用户名相同")
	}
	return nil
}

var usernameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._@-]{0,63}$`)

// NewFirstAdmin 校验并生成 zeokeel init 创建的首个平台管理员（传给 store.BootstrapOptions.Admin）。
// 用户名转为小写；密码按默认策略校验后以 argon2id 哈希。
func NewFirstAdmin(username, displayName, email, password string) (store.FirstAdmin, error) {
	u := strings.ToLower(strings.TrimSpace(username))
	if !usernameRE.MatchString(u) || u == "system" {
		return store.FirstAdmin{}, fmt.Errorf("用户名 %q 不合法", username)
	}
	if err := ValidatePassword(u, password, PasswordPolicy{}); err != nil {
		return store.FirstAdmin{}, err
	}
	h, err := crypto.HashPassword(password)
	if err != nil {
		return store.FirstAdmin{}, err
	}
	if displayName == "" {
		displayName = u
	}
	return store.FirstAdmin{Username: u, DisplayName: displayName, Email: email, PasswordHash: h}, nil
}
