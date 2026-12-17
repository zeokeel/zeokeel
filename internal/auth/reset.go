package auth

// LoginFailureKey 返回用户名在 platform.login_failure 中的键（忽略大小写）。
// zeokeel user reset-password 重置密码时据此清除失败计数与锁定（第 15.2 节）。
func LoginFailureKey(username string) string { return failureKey(username) }
