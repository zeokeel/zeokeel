package crypto

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testKEK(b byte) []byte { return bytes.Repeat([]byte{b}, KeySize) }

func writeKEKFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "kek")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadKEKFile(t *testing.T) {
	key := testKEK(7)
	p := writeKEKFile(t, base64.StdEncoding.EncodeToString(key)+"\n") // openssl 输出带换行
	got, err := LoadKEKFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, key) {
		t.Fatal("KEK 内容不一致")
	}
}

func TestLoadKEKFileRejectsWrongLength(t *testing.T) {
	p := writeKEKFile(t, base64.StdEncoding.EncodeToString(make([]byte, 16)))
	if _, err := LoadKEKFile(p); err == nil {
		t.Fatal("16 字节 KEK 应被拒绝")
	}
	p = writeKEKFile(t, "not base64!!")
	if _, err := LoadKEKFile(p); err == nil {
		t.Fatal("非 Base64 应被拒绝")
	}
	if _, err := LoadKEKFile(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("文件不存在应报错")
	}
}

func TestKEKRingCurrentIsMaxVersion(t *testing.T) {
	r, err := NewKEKRing(map[int][]byte{1: testKEK(1), 2: testKEK(2)})
	if err != nil {
		t.Fatal(err)
	}
	if v := r.CurrentVersion(); v != 2 {
		t.Fatalf("CurrentVersion = %d, want 2", v)
	}
	if _, err := NewKEKRing(nil); err == nil {
		t.Fatal("空 KEK 列表应报错")
	}
	if _, err := NewKEKRing(map[int][]byte{1: make([]byte, 5)}); err == nil {
		t.Fatal("长度错误的 KEK 应报错")
	}
	if _, err := NewKEKRing(map[int][]byte{0: testKEK(1)}); err == nil {
		t.Fatal("版本号必须 ≥ 1")
	}
}

func TestLoadKEKRingFiles(t *testing.T) {
	p1 := writeKEKFile(t, base64.StdEncoding.EncodeToString(testKEK(1)))
	p2 := writeKEKFile(t, base64.StdEncoding.EncodeToString(testKEK(2)))
	r, err := LoadKEKRing([]KEKFile{{Version: 1, File: p1}, {Version: 2, File: p2}})
	if err != nil {
		t.Fatal(err)
	}
	if r.CurrentVersion() != 2 {
		t.Fatal("应选最大版本")
	}
	if _, err := LoadKEKRing([]KEKFile{{Version: 1, File: p1}, {Version: 1, File: p2}}); err == nil {
		t.Fatal("重复版本应报错")
	}
}

func TestGenerateAndOpenDataKey(t *testing.T) {
	r, _ := NewKEKRing(map[int][]byte{1: testKEK(1)})
	rec, dek, err := r.GenerateDataKey("dek_idp_2026", "idp")
	if err != nil {
		t.Fatal(err)
	}
	if rec.ID != "dek_idp_2026" || rec.Purpose != "idp" || rec.KEKVersion != 1 {
		t.Fatalf("记录字段错误: %+v", rec)
	}
	// 12 字节 nonce ‖ 32 字节密文 ‖ 16 字节标签
	if len(rec.Ciphertext) != 12+KeySize+16 {
		t.Fatalf("DEK 密文长度 = %d", len(rec.Ciphertext))
	}
	got, err := r.OpenDataKey(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, dek) {
		t.Fatal("解开的 DEK 不一致")
	}
	if _, _, err := r.GenerateDataKey("Bad-ID", "x"); err == nil {
		t.Fatal("非法 dek_id 应被拒绝")
	}
}

func TestOpenDataKeyUsesRecordedKEKVersion(t *testing.T) {
	old, _ := NewKEKRing(map[int][]byte{1: testKEK(1)})
	rec, dek, _ := old.GenerateDataKey("dek_a", "a")
	both, _ := NewKEKRing(map[int][]byte{1: testKEK(1), 2: testKEK(2)})
	got, err := both.OpenDataKey(rec)
	if err != nil || !bytes.Equal(got, dek) {
		t.Fatalf("应按 kek_version=1 解密: %v", err)
	}
	onlyNew, _ := NewKEKRing(map[int][]byte{2: testKEK(2)})
	if _, err := onlyNew.OpenDataKey(rec); !errors.Is(err, ErrUnknownKEKVersion) {
		t.Fatalf("缺少 KEK 版本时应返回 ErrUnknownKEKVersion, got %v", err)
	}
	wrong, _ := NewKEKRing(map[int][]byte{1: testKEK(9)})
	if _, err := wrong.OpenDataKey(rec); err == nil {
		t.Fatal("错误 KEK 应解密失败")
	}
}

func TestRewrapDataKey(t *testing.T) {
	both, _ := NewKEKRing(map[int][]byte{1: testKEK(1), 2: testKEK(2)})
	old, _ := NewKEKRing(map[int][]byte{1: testKEK(1)})
	rec, dek, _ := old.GenerateDataKey("dek_a", "a")
	nrec, err := both.RewrapDataKey(rec)
	if err != nil {
		t.Fatal(err)
	}
	if nrec.KEKVersion != 2 || nrec.ID != rec.ID || nrec.Purpose != rec.Purpose {
		t.Fatalf("重新加密后的记录错误: %+v", nrec)
	}
	onlyNew, _ := NewKEKRing(map[int][]byte{2: testKEK(2)})
	got, err := onlyNew.OpenDataKey(nrec)
	if err != nil || !bytes.Equal(got, dek) {
		t.Fatalf("新 KEK 应能解开: %v", err)
	}
}

func newTestKeyring(t *testing.T) *Keyring {
	t.Helper()
	k := NewKeyring()
	if err := k.Add("dek_test", bytes.Repeat([]byte{3}, KeySize)); err != nil {
		t.Fatal(err)
	}
	return k
}

func TestEncryptFormat(t *testing.T) {
	k := newTestKeyring(t)
	ct, err := k.Encrypt("dek_test", []byte("秘密"))
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(ct, ":")
	if len(parts) != 4 || parts[0] != "v1" || parts[1] != "dek_test" {
		t.Fatalf("密文格式错误: %s", ct)
	}
	nonce, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil || len(nonce) != 12 {
		t.Fatalf("nonce 应为 12 字节标准 Base64: %v", err)
	}
	body, err := base64.StdEncoding.DecodeString(parts[3])
	if err != nil || len(body) != len("秘密")+16 {
		t.Fatalf("密文应含 16 字节标签: %v %d", err, len(body))
	}
	pt, err := k.Decrypt(ct)
	if err != nil || string(pt) != "秘密" {
		t.Fatalf("解密失败: %v", err)
	}
	ct2, _ := k.Encrypt("dek_test", []byte("秘密"))
	if ct2 == ct {
		t.Fatal("每次加密的 nonce 必须随机")
	}
}

func TestDecryptRejects(t *testing.T) {
	k := newTestKeyring(t)
	ct, _ := k.Encrypt("dek_test", []byte("x"))
	parts := strings.Split(ct, ":")
	cases := map[string]string{
		"版本不是 v1":  "v2:" + strings.Join(parts[1:], ":"),
		"段数不对":     ct + ":extra",
		"未知 DEK":   "v1:dek_other:" + parts[2] + ":" + parts[3],
		"nonce 错误": "v1:dek_test:AAAA:" + parts[3],
		"篡改":       "v1:dek_test:" + parts[2] + ":" + base64.StdEncoding.EncodeToString(append([]byte{1}, mustB64(parts[3])[1:]...)),
		"非 Base64": "v1:dek_test:" + parts[2] + ":@@@",
		"非法 id":    "v1:DEK:" + parts[2] + ":" + parts[3],
	}
	for name, s := range cases {
		if _, err := k.Decrypt(s); err == nil {
			t.Errorf("%s: 应拒绝解密", name)
		}
	}
	if _, err := k.Encrypt("dek_missing", []byte("x")); !errors.Is(err, ErrUnknownDataKey) {
		t.Errorf("未知 DEK 加密应返回 ErrUnknownDataKey, got %v", err)
	}
}

func TestKeyringAddValidates(t *testing.T) {
	k := NewKeyring()
	if err := k.Add("dek_x", make([]byte, 10)); err == nil {
		t.Fatal("DEK 长度必须 32")
	}
	if err := k.Add("Dek", make([]byte, KeySize)); err == nil {
		t.Fatal("dek_id 字符集 [a-z0-9_]")
	}
}

func mustB64(s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}
