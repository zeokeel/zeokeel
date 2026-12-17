package auth

import "testing"

// LoginFailureKey 与登录失败计数使用的键一致（zeokeel user reset-password 清除锁定，第 15.2 节）。
func TestLoginFailureKey(t *testing.T) {
	if got := LoginFailureKey("Admin"); got != failureKey("admin") || got != "user:admin" {
		t.Fatalf("LoginFailureKey = %q", got)
	}
}
