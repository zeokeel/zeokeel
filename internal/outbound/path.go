package outbound

import (
	"net/url"
	"strings"
)

// NormalizePath 规范化请求路径（第 16.6 节 "路径限制"）：百分号解码一次（解码后仍含编码的 /、\、. 时拒绝）、
// 合并重复的 /、去掉 . 段、解析 .. 段（越过根时拒绝）。返回以 / 开头的路径；原路径以 / 结尾时保留结尾的 /。
// 调用方必须用返回值发出请求，禁止 "匹配用规范化路径、发送用原始路径"。
func NormalizePath(p string) (string, error) {
	dec, err := url.PathUnescape(p)
	if err != nil {
		return "", &DeniedError{Reason: "路径中的百分号编码无效"}
	}
	lower := strings.ToLower(dec)
	for _, enc := range []string{"%2f", "%5c", "%2e"} {
		if strings.Contains(lower, enc) {
			return "", &DeniedError{Reason: "路径解码后仍含编码的 /、\\ 或 ."}
		}
	}
	if strings.Contains(dec, "\\") {
		return "", &DeniedError{Reason: "路径不能包含 \\"}
	}
	segs := strings.Split(dec, "/")
	out := make([]string, 0, len(segs))
	for _, s := range segs {
		switch s {
		case "", ".":
		case "..":
			if len(out) == 0 {
				return "", &DeniedError{Reason: "路径中的 .. 越过了根"}
			}
			out = out[:len(out)-1]
		default:
			out = append(out, s)
		}
	}
	res := "/" + strings.Join(out, "/")
	if len(out) > 0 && segs[len(segs)-1] == "" {
		res += "/"
	}
	return res, nil
}

// MatchPath 判断规范化后的路径是否匹配模式；模式中的 * 只匹配一个非空路径段。
func MatchPath(pattern, path string) bool {
	ps := strings.Split(pattern, "/")
	xs := strings.Split(path, "/")
	if len(ps) != len(xs) {
		return false
	}
	for i := range ps {
		if ps[i] == "*" {
			if xs[i] == "" {
				return false
			}
			continue
		}
		if ps[i] != xs[i] {
			return false
		}
	}
	return true
}

// CheckPath 规范化路径并按路径白名单（如 Connector 的 allowedPaths）检查；allowed 为空时只规范化。
// 返回应当实际发送的路径。
func CheckPath(p string, allowed []string) (string, error) {
	n, err := NormalizePath(p)
	if err != nil {
		return "", err
	}
	if len(allowed) == 0 {
		return n, nil
	}
	for _, a := range allowed {
		if MatchPath(a, n) {
			return n, nil
		}
	}
	return "", &DeniedError{Reason: "路径 " + n + " 不在允许的路径白名单中"}
}
