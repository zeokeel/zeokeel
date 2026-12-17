package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
)

// KeySize 是 KEK 与 DEK 的长度（AES-256）。
const KeySize = 32

const (
	nonceSize      = 12
	ciphertextVer  = "v1"
	gcmTagOverhead = 16
)

var (
	// ErrUnknownKEKVersion 表示 data_key 记录的 kek_version 不在当前配置的 KEK 中。
	ErrUnknownKEKVersion = errors.New("未配置该版本的 KEK")
	// ErrUnknownDataKey 表示密文引用的 DEK 未加载。
	ErrUnknownDataKey = errors.New("未知的数据密钥")
	// ErrMalformedCiphertext 表示密文不是 v1:<dek_id>:<nonce>:<ciphertext> 格式。
	ErrMalformedCiphertext = errors.New("密文格式错误")
)

var dekIDRe = regexp.MustCompile(`^[a-z0-9_]+$`)

// ValidDataKeyID 判断 dek_id 是否符合字符集 [a-z0-9_]（规格第 4.4 节）。
func ValidDataKeyID(id string) bool { return dekIDRe.MatchString(id) }

// KEKFile 是配置 security.kek_files 的一项。
type KEKFile struct {
	Version int
	File    string
}

// LoadKEKFile 读取 Base64 编码的 32 字节 KEK 文件（首尾空白忽略）。
func LoadKEKFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 KEK 文件: %w", err)
	}
	return ParseKEK(string(raw))
}

// ParseKEK 解析 Base64 编码的 32 字节 KEK。
func ParseKEK(s string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("KEK 不是合法的 Base64: %w", err)
	}
	if len(key) != KeySize {
		return nil, fmt.Errorf("KEK 长度为 %d 字节，必须为 %d 字节", len(key), KeySize)
	}
	return key, nil
}

// KEKRing 保存一个或多个版本的 KEK；新建 DEK 使用版本号最大的 KEK。
type KEKRing struct {
	keys    map[int][]byte
	current int
}

// NewKEKRing 由版本 → KEK 构造。版本号必须 ≥ 1。
func NewKEKRing(keys map[int][]byte) (*KEKRing, error) {
	if len(keys) == 0 {
		return nil, errors.New("至少需要一个 KEK")
	}
	r := &KEKRing{keys: map[int][]byte{}}
	for v, k := range keys {
		if v < 1 {
			return nil, fmt.Errorf("KEK 版本号必须 ≥ 1，得到 %d", v)
		}
		if len(k) != KeySize {
			return nil, fmt.Errorf("KEK 版本 %d 长度为 %d 字节，必须为 %d 字节", v, len(k), KeySize)
		}
		r.keys[v] = append([]byte(nil), k...)
		if v > r.current {
			r.current = v
		}
	}
	return r, nil
}

// LoadKEKRing 从文件加载各版本 KEK（security.kek_files；kek_file 等价于版本 1）。
func LoadKEKRing(files []KEKFile) (*KEKRing, error) {
	keys := map[int][]byte{}
	for _, f := range files {
		if _, dup := keys[f.Version]; dup {
			return nil, fmt.Errorf("KEK 版本 %d 重复", f.Version)
		}
		k, err := LoadKEKFile(f.File)
		if err != nil {
			return nil, fmt.Errorf("KEK 版本 %d: %w", f.Version, err)
		}
		keys[f.Version] = k
	}
	return NewKEKRing(keys)
}

// CurrentVersion 返回新建 DEK 使用的 KEK 版本（最大版本号）。
func (r *KEKRing) CurrentVersion() int { return r.current }

// DataKeyRecord 对应 platform.data_key 的一行。
type DataKeyRecord struct {
	ID         string
	Purpose    string
	Ciphertext []byte // 12 字节 nonce ‖ 密文 ‖ 16 字节认证标签
	KEKVersion int
}

// GenerateDataKey 生成随机 DEK，并用当前 KEK 加密为 data_key 记录。
func (r *KEKRing) GenerateDataKey(id, purpose string) (DataKeyRecord, []byte, error) {
	if !ValidDataKeyID(id) {
		return DataKeyRecord{}, nil, fmt.Errorf("dek_id %q 不符合 [a-z0-9_]", id)
	}
	dek := make([]byte, KeySize)
	if _, err := rand.Read(dek); err != nil {
		return DataKeyRecord{}, nil, fmt.Errorf("生成 DEK: %w", err)
	}
	rec, err := r.WrapDataKey(id, purpose, dek)
	return rec, dek, err
}

// WrapDataKey 用当前 KEK 加密给定的 DEK。
func (r *KEKRing) WrapDataKey(id, purpose string, dek []byte) (DataKeyRecord, error) {
	if !ValidDataKeyID(id) {
		return DataKeyRecord{}, fmt.Errorf("dek_id %q 不符合 [a-z0-9_]", id)
	}
	if len(dek) != KeySize {
		return DataKeyRecord{}, fmt.Errorf("DEK 长度必须为 %d 字节", KeySize)
	}
	ct, err := seal(r.keys[r.current], dek)
	if err != nil {
		return DataKeyRecord{}, err
	}
	return DataKeyRecord{ID: id, Purpose: purpose, Ciphertext: ct, KEKVersion: r.current}, nil
}

// OpenDataKey 按记录的 kek_version 选择 KEK 解密 DEK。
func (r *KEKRing) OpenDataKey(rec DataKeyRecord) ([]byte, error) {
	kek, ok := r.keys[rec.KEKVersion]
	if !ok {
		return nil, fmt.Errorf("数据密钥 %s（kek_version=%d）: %w", rec.ID, rec.KEKVersion, ErrUnknownKEKVersion)
	}
	dek, err := open(kek, rec.Ciphertext)
	if err != nil {
		return nil, fmt.Errorf("解密数据密钥 %s: %w", rec.ID, err)
	}
	if len(dek) != KeySize {
		return nil, fmt.Errorf("数据密钥 %s 长度错误", rec.ID)
	}
	return dek, nil
}

// RewrapDataKey 用当前（最大版本）KEK 重新加密 DEK（zeokeel rotate-kek）。
func (r *KEKRing) RewrapDataKey(rec DataKeyRecord) (DataKeyRecord, error) {
	dek, err := r.OpenDataKey(rec)
	if err != nil {
		return DataKeyRecord{}, err
	}
	return r.WrapDataKey(rec.ID, rec.Purpose, dek)
}

// Keyring 保存已解密的 DEK，按第 4.4 节格式加解密数据。并发安全。
type Keyring struct {
	mu   sync.RWMutex
	deks map[string][]byte
}

// NewKeyring 创建空的 Keyring。
func NewKeyring() *Keyring { return &Keyring{deks: map[string][]byte{}} }

// Add 加入一个已解密的 DEK。
func (k *Keyring) Add(id string, dek []byte) error {
	if !ValidDataKeyID(id) {
		return fmt.Errorf("dek_id %q 不符合 [a-z0-9_]", id)
	}
	if len(dek) != KeySize {
		return fmt.Errorf("DEK %s 长度为 %d 字节，必须为 %d 字节", id, len(dek), KeySize)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.deks[id] = append([]byte(nil), dek...)
	return nil
}

func (k *Keyring) get(id string) ([]byte, error) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	d, ok := k.deks[id]
	if !ok {
		return nil, fmt.Errorf("%s: %w", id, ErrUnknownDataKey)
	}
	return d, nil
}

// Encrypt 用指定 DEK 加密，返回 v1:<dek_id>:<nonce>:<ciphertext>。
func (k *Keyring) Encrypt(dekID string, plaintext []byte) (string, error) {
	dek, err := k.get(dekID)
	if err != nil {
		return "", err
	}
	sealed, err := seal(dek, plaintext)
	if err != nil {
		return "", err
	}
	enc := base64.StdEncoding
	return ciphertextVer + ":" + dekID + ":" + enc.EncodeToString(sealed[:nonceSize]) + ":" + enc.EncodeToString(sealed[nonceSize:]), nil
}

// Decrypt 解密 Encrypt 的输出。
func (k *Keyring) Decrypt(s string) ([]byte, error) {
	parts := strings.Split(s, ":")
	if len(parts) != 4 || parts[0] != ciphertextVer || !ValidDataKeyID(parts[1]) {
		return nil, ErrMalformedCiphertext
	}
	nonce, err := base64.StdEncoding.Strict().DecodeString(parts[2])
	if err != nil || len(nonce) != nonceSize {
		return nil, ErrMalformedCiphertext
	}
	body, err := base64.StdEncoding.Strict().DecodeString(parts[3])
	if err != nil || len(body) < gcmTagOverhead {
		return nil, ErrMalformedCiphertext
	}
	dek, err := k.get(parts[1])
	if err != nil {
		return nil, err
	}
	return open(dek, append(nonce, body...))
}

// seal 返回 nonce ‖ 密文 ‖ 标签。
func seal(key, plaintext []byte) ([]byte, error) {
	aead, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("生成 nonce: %w", err)
	}
	return aead.Seal(nonce, nonce, plaintext, nil), nil
}

func open(key, sealed []byte) ([]byte, error) {
	aead, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < nonceSize+gcmTagOverhead {
		return nil, ErrMalformedCiphertext
	}
	pt, err := aead.Open(nil, sealed[:nonceSize], sealed[nonceSize:], nil)
	if err != nil {
		return nil, fmt.Errorf("AES-GCM 认证失败: %w", err)
	}
	return pt, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("AES: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("GCM: %w", err)
	}
	return aead, nil
}
