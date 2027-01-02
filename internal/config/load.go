package config

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/knadh/koanf/v2"
)

// Options 指定配置来源。优先级从低到高：内置默认值 → 配置文件 → 环境变量 → Overrides（命令行参数）。
type Options struct {
	// File 是 --config 指定的配置文件；指定时必须存在。
	File string
	// DefaultPath 是未指定 File 时尝试读取的文件（不存在时忽略）；为空时使用 DefaultPath 常量。
	DefaultPath string
	// Environ 是环境变量（"K=V" 形式），通常为 os.Environ()。
	Environ []string
	// Overrides 是命令行参数覆盖，键为点分配置键（如 "server.listen"）。
	Overrides map[string]any
}

// ValidationError 汇总配置中的全部问题。
type ValidationError struct {
	Problems []string
}

func (e *ValidationError) Error() string {
	return "配置校验失败：\n  - " + strings.Join(e.Problems, "\n  - ")
}

// mapProvider 把已解析好的嵌套 map 作为 koanf 的数据源。
type mapProvider map[string]any

func (m mapProvider) ReadBytes() ([]byte, error) { return nil, errors.New("不支持") }
func (m mapProvider) Read() (map[string]any, error) {
	return map[string]any(m), nil
}

// Load 按优先级合并各来源，解码为 Config 并校验；任何问题都返回 *ValidationError（列出全部问题）。
func Load(opts Options) (*Config, error) {
	k := koanf.New(".")
	def := Defaults()
	if err := k.Load(mapProvider(encode(reflect.ValueOf(def))), nil); err != nil {
		return nil, fmt.Errorf("加载默认配置: %w", err)
	}

	path, required := opts.File, true
	if path == "" {
		path, required = opts.DefaultPath, false
		if path == "" {
			path = DefaultPath
		}
	}
	if err := loadFile(k, path, required); err != nil {
		return nil, err
	}

	for _, kv := range opts.Environ {
		name, val, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(name, EnvPrefix) {
			continue
		}
		key := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(name, EnvPrefix), "__", "."))
		if err := k.Set(key, val); err != nil {
			return nil, fmt.Errorf("应用环境变量 %s: %w", name, err)
		}
	}
	for key, val := range opts.Overrides {
		if err := k.Set(key, val); err != nil {
			return nil, fmt.Errorf("应用命令行参数 %s: %w", key, err)
		}
	}

	var problems []string
	known := map[string]bool{}
	groups := map[string]bool{}
	collectKeys(reflect.TypeOf(Config{}), "", known, groups)
	keys := k.Keys()
	slices.Sort(keys)
	for _, key := range keys {
		if known[key] || (groups[key] && k.Get(key) == nil) {
			continue
		}
		problems = append(problems, "未知配置项 "+key)
	}

	cfg := def
	decodeStruct(k, reflect.ValueOf(&cfg).Elem(), "", &problems)
	if len(problems) > 0 {
		return nil, &ValidationError{Problems: problems}
	}
	cfg.resolveStreamTimeout()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func loadFile(k *koanf.Koanf, path string, required bool) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if !required && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("读取配置文件 %s: %w", path, err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("解析配置文件 %s: %w", path, err)
	}
	if err := k.Load(mapProvider(m), nil); err != nil {
		return fmt.Errorf("加载配置文件 %s: %w", path, err)
	}
	return nil
}

// tagName 返回字段的配置键名。
func tagName(f reflect.StructField) string { return f.Tag.Get("koanf") }

func joinKey(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "." + name
}

var (
	durationType = reflect.TypeOf(time.Duration(0))
	byteSizeType = reflect.TypeOf(ByteSize(0))
	kekListType  = reflect.TypeOf([]KEKFile(nil))
)

// collectKeys 收集全部叶子键（known）与分组键（groups）。
func collectKeys(t reflect.Type, prefix string, known, groups map[string]bool) {
	for i := range t.NumField() {
		f := t.Field(i)
		key := joinKey(prefix, tagName(f))
		if f.Type.Kind() == reflect.Struct {
			groups[key] = true
			collectKeys(f.Type, key, known, groups)
			continue
		}
		known[key] = true
	}
}

// encode 把配置结构转换为嵌套 map（用于加载默认值、输出脱敏配置）。
func encode(v reflect.Value) map[string]any {
	out := map[string]any{}
	t := v.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		fv := v.Field(i)
		switch {
		case f.Type.Kind() == reflect.Struct:
			out[tagName(f)] = encode(fv)
		case f.Type == kekListType:
			list := make([]any, 0, fv.Len())
			for j := range fv.Len() {
				kf := fv.Index(j).Interface().(KEKFile)
				list = append(list, map[string]any{"version": kf.Version, "file": kf.File})
			}
			out[tagName(f)] = list
		default:
			out[tagName(f)] = fv.Interface()
		}
	}
	return out
}

func decodeStruct(k *koanf.Koanf, v reflect.Value, prefix string, problems *[]string) {
	t := v.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		key := joinKey(prefix, tagName(f))
		if f.Type.Kind() == reflect.Struct {
			decodeStruct(k, v.Field(i), key, problems)
			continue
		}
		if !k.Exists(key) {
			continue
		}
		if err := decodeLeaf(v.Field(i), k.Get(key)); err != nil {
			*problems = append(*problems, fmt.Sprintf("%s: %v", key, err))
		}
	}
}

func decodeLeaf(dst reflect.Value, raw any) error {
	switch dst.Type() {
	case durationType:
		d, err := toDuration(raw)
		if err != nil {
			return err
		}
		dst.SetInt(int64(d))
		return nil
	case byteSizeType:
		b, err := toByteSize(raw)
		if err != nil {
			return err
		}
		dst.SetInt(int64(b))
		return nil
	case kekListType:
		l, err := toKEKList(raw)
		if err != nil {
			return err
		}
		dst.Set(reflect.ValueOf(l))
		return nil
	}
	switch dst.Kind() {
	case reflect.String:
		s, ok := raw.(string)
		if !ok {
			return fmt.Errorf("应为字符串，实际为 %v", raw)
		}
		dst.SetString(s)
	case reflect.Bool:
		b, err := toBool(raw)
		if err != nil {
			return err
		}
		dst.SetBool(b)
	case reflect.Int, reflect.Int64:
		n, err := toInt(raw)
		if err != nil {
			return err
		}
		dst.SetInt(n)
	case reflect.Float64:
		f, err := toFloat(raw)
		if err != nil {
			return err
		}
		dst.SetFloat(f)
	case reflect.Slice:
		l, err := toStrings(raw)
		if err != nil {
			return err
		}
		dst.Set(reflect.ValueOf(l))
	default:
		return fmt.Errorf("内部错误：不支持的配置类型 %s", dst.Type())
	}
	return nil
}

func toDuration(raw any) (time.Duration, error) {
	switch x := raw.(type) {
	case time.Duration:
		return x, nil
	case string:
		d, err := time.ParseDuration(strings.TrimSpace(x))
		if err != nil {
			return 0, fmt.Errorf("无法解析时长 %q（示例：30s、5m、8h）", x)
		}
		return d, nil
	}
	if n, err := toInt(raw); err == nil && n == 0 {
		return 0, nil
	}
	return 0, fmt.Errorf("应为时长（示例：30s、5m、8h），实际为 %v", raw)
}

func toByteSize(raw any) (ByteSize, error) {
	switch x := raw.(type) {
	case ByteSize:
		return x, nil
	case string:
		return ParseByteSize(x)
	}
	n, err := toInt(raw)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("应为字节数（示例：100MiB），实际为 %v", raw)
	}
	return ByteSize(n), nil
}

func toInt(raw any) (int64, error) {
	switch x := raw.(type) {
	case int:
		return int64(x), nil
	case int64:
		return x, nil
	case uint64:
		if x > math.MaxInt64 {
			return 0, fmt.Errorf("整数 %d 超出范围", x)
		}
		return int64(x), nil
	case float64:
		if x != math.Trunc(x) {
			return 0, fmt.Errorf("应为整数，实际为 %v", x)
		}
		return int64(x), nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("应为整数，实际为 %q", x)
		}
		return n, nil
	}
	return 0, fmt.Errorf("应为整数，实际为 %v", raw)
}

func toFloat(raw any) (float64, error) {
	switch x := raw.(type) {
	case float64:
		return x, nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return 0, fmt.Errorf("应为数字，实际为 %q", x)
		}
		return f, nil
	}
	n, err := toInt(raw)
	if err != nil {
		return 0, fmt.Errorf("应为数字，实际为 %v", raw)
	}
	return float64(n), nil
}

func toBool(raw any) (bool, error) {
	switch x := raw.(type) {
	case bool:
		return x, nil
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(x))
		if err != nil {
			return false, fmt.Errorf("应为 true 或 false，实际为 %q", x)
		}
		return b, nil
	}
	return false, fmt.Errorf("应为 true 或 false，实际为 %v", raw)
}

// toStrings 接受 YAML 列表，或环境变量中以逗号分隔的字符串。
func toStrings(raw any) ([]string, error) {
	switch x := raw.(type) {
	case nil:
		return []string{}, nil
	case []string:
		return slices.Clone(x), nil
	case string:
		out := []string{}
		for p := range strings.SplitSeq(x, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out, nil
	case []any:
		out := make([]string, 0, len(x))
		for i, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("第 %d 项应为字符串，实际为 %v", i, e)
			}
			out = append(out, s)
		}
		return out, nil
	}
	return nil, fmt.Errorf("应为字符串列表，实际为 %v", raw)
}

func toKEKList(raw any) ([]KEKFile, error) {
	list, ok := raw.([]any)
	if !ok {
		if raw == nil {
			return nil, nil
		}
		return nil, fmt.Errorf("应为 {version, file} 列表，实际为 %v", raw)
	}
	out := make([]KEKFile, 0, len(list))
	for i, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("第 %d 项应为 {version, file}，实际为 %v", i, e)
		}
		var kf KEKFile
		for key, v := range m {
			switch key {
			case "version":
				n, err := toInt(v)
				if err != nil {
					return nil, fmt.Errorf("第 %d 项 version: %v", i, err)
				}
				if n < math.MinInt32 || n > math.MaxInt32 {
					return nil, fmt.Errorf("第 %d 项 version 超出范围：%d", i, n)
				}
				kf.Version = int(n)
			case "file":
				s, ok := v.(string)
				if !ok {
					return nil, fmt.Errorf("第 %d 项 file 应为字符串", i)
				}
				kf.File = s
			default:
				return nil, fmt.Errorf("第 %d 项含未知键 %s", i, key)
			}
		}
		out = append(out, kf)
	}
	return out, nil
}
