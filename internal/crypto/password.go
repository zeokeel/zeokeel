package crypto

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"

	"golang.org/x/crypto/argon2"
)

// argonParams 是 argon2id 参数；memory 单位 KiB。
type argonParams struct {
	memory  uint32
	time    uint32
	threads uint8
}

// 规格第 4.4 节：m=64MiB, t=3, p=2。
var defaultArgon = argonParams{memory: 64 * 1024, time: 3, threads: 2}

const (
	argonSaltLen = 16
	argonKeyLen  = 32
)

var errBadHash = errors.New("密码哈希格式错误")

// argonSlots 限制同时进行的 argon2id 计算数：每次计算占用 m（64 MiB）内存与 p（2）个线程，
// max(1, GOMAXPROCS/2) 个并发即可用满 CPU；更多的并发只增加内存（登录风暴时换页，吞吐反而下降），因此排队等待（ADR-099）。
var argonSlots = make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2))

// withArgonSlot 占用一个计算槽执行 fn。
func withArgonSlot(fn func()) {
	argonSlots <- struct{}{}
	defer func() { <-argonSlots }()
	fn()
}

// HashPassword 返回 PHC 格式的 argon2id 哈希：$argon2id$v=19$m=65536,t=3,p=2$<salt>$<hash>。
func HashPassword(password string) (string, error) {
	salt := make([]byte, argonSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("生成盐: %w", err)
	}
	return encodeArgon(password, salt, defaultArgon), nil
}

func hashWith(password string, p argonParams) string {
	salt := make([]byte, argonSaltLen)
	_, _ = rand.Read(salt)
	return encodeArgon(password, salt, p)
}

func encodeArgon(password string, salt []byte, p argonParams) string {
	var key []byte
	withArgonSlot(func() { key = argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, argonKeyLen) })
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.memory, p.time, p.threads, enc.EncodeToString(salt), enc.EncodeToString(key))
}

func decodeArgon(encoded string) (argonParams, []byte, []byte, error) {
	var p argonParams
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return p, nil, nil, errBadHash
	}
	var ver int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &ver); err != nil || ver != argon2.Version {
		return p, nil, nil, errBadHash
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.memory, &p.time, &p.threads); err != nil ||
		p.memory == 0 || p.time == 0 || p.threads == 0 {
		return p, nil, nil, errBadHash
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return p, nil, nil, errBadHash
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(key) == 0 {
		return p, nil, nil, errBadHash
	}
	return p, salt, key, nil
}

// VerifyPassword 按哈希中存储的参数验证密码（常数时间比较）。
func VerifyPassword(password, encoded string) (bool, error) {
	p, salt, key, err := decodeArgon(encoded)
	if err != nil {
		return false, err
	}
	var got []byte
	withArgonSlot(func() { got = argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, uint32(len(key))) })
	return subtle.ConstantTimeCompare(got, key) == 1, nil
}

// NeedsRehash 判断哈希参数是否与当前规格参数不同（登录成功后可重新哈希）。
func NeedsRehash(encoded string) bool {
	p, _, _, err := decodeArgon(encoded)
	return err != nil || p != defaultArgon
}
