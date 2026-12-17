package config

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"reflect"
	"strings"
)

// RedactedValue 替代敏感配置的值。
const RedactedValue = "***"

// Redacted 返回脱敏后的配置（嵌套 map）：标记为 secret 的项（密码文件、KEK、S3 密钥）非空时替换为 "***"，
// 连接地址中的密码也替换为 "***"。
func (c *Config) Redacted() map[string]any {
	return redactStruct(reflect.ValueOf(*c))
}

func redactStruct(v reflect.Value) map[string]any {
	out := encode(v)
	t := v.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		name := tagName(f)
		fv := v.Field(i)
		switch {
		case f.Type.Kind() == reflect.Struct:
			out[name] = redactStruct(fv)
		case f.Tag.Get("secret") == "true":
			if !fv.IsZero() && !(fv.Kind() == reflect.Slice && fv.Len() == 0) {
				out[name] = RedactedValue
			}
		case f.Type.Kind() == reflect.String && strings.Contains(name, "url"):
			out[name] = redactURL(fv.String())
		case f.Type == durationType || f.Type == byteSizeType:
			out[name] = fmt.Sprint(fv.Interface())
		}
	}
	return out
}

func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	if _, has := u.User.Password(); has {
		u.User = url.UserPassword(u.User.Username(), RedactedValue)
		return strings.Replace(u.String(), url.QueryEscape(RedactedValue), RedactedValue, 1)
	}
	return raw
}

// String 以 JSON 输出脱敏后的配置。
func (c *Config) String() string {
	b, err := json.Marshal(c.Redacted())
	if err != nil {
		return "<配置无法序列化>"
	}
	return string(b)
}

// LogValue 实现 slog.LogValuer，记录日志时只输出脱敏后的配置。
func (c *Config) LogValue() slog.Value { return slog.StringValue(c.String()) }

// ReadSecretFile 读取 *_file 形式的敏感项（适配 Kubernetes / Docker Secret），去掉末尾换行。
// path 为空时返回空字符串。
func ReadSecretFile(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取密钥文件: %w", err)
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}
