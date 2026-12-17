package main

import "context"

// mimeAllowlistOverride 读取平台设置 files.mime_allowlist（platform.Service 实现；未设置时返回 nil）。
type mimeAllowlistOverride interface {
	FileMIMEAllowlist(ctx context.Context) ([]string, error)
}

// filesAllowlist 构造 files.Deps.Allowlist：平台设置存在时覆盖配置文件默认值 def（第 13.1.3 节、第 15.1.2 节）。
// 每次上传读取一次，修改设置后所有实例立即生效。
func filesAllowlist(def []string, src mimeAllowlistOverride) func(context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) {
		l, err := src.FileMIMEAllowlist(ctx)
		if err != nil {
			return nil, err
		}
		if l == nil {
			return def, nil
		}
		return l, nil
	}
}
