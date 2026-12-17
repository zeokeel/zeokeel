package config

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ByteSize 是字节数。配置中写作 "100MiB"（二进制单位）或 "100MB"（十进制单位），纯数字表示字节。
type ByteSize int64

// 常用单位。
const (
	KB  ByteSize = 1000
	MB  ByteSize = 1000 * KB
	GB  ByteSize = 1000 * MB
	KiB ByteSize = 1 << 10
	MiB ByteSize = 1 << 20
	GiB ByteSize = 1 << 30
)

var byteUnits = []struct {
	suffix string
	mult   ByteSize
}{
	// 先匹配较长的后缀。
	{"kib", KiB}, {"mib", MiB}, {"gib", GiB},
	{"kb", KB}, {"mb", MB}, {"gb", GB},
	{"b", 1},
}

// ParseByteSize 解析字节数，单位不区分大小写。
func ParseByteSize(s string) (ByteSize, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	mult := ByteSize(1)
	for _, u := range byteUnits {
		if strings.HasSuffix(t, u.suffix) {
			t = strings.TrimSpace(strings.TrimSuffix(t, u.suffix))
			mult = u.mult
			break
		}
	}
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("无法解析字节数 %q（示例：100MiB、100MB、1024）", s)
	}
	if n > math.MaxInt64/int64(mult) {
		return 0, fmt.Errorf("字节数 %q 超出范围", s)
	}
	return ByteSize(n) * mult, nil
}

// String 以能整除的最大二进制单位输出。
func (b ByteSize) String() string {
	for _, u := range []struct {
		s string
		m ByteSize
	}{{"GiB", GiB}, {"MiB", MiB}, {"KiB", KiB}} {
		if b != 0 && b%u.m == 0 {
			return strconv.FormatInt(int64(b/u.m), 10) + u.s
		}
	}
	return strconv.FormatInt(int64(b), 10) + "B"
}
