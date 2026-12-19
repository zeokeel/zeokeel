package browserext

import (
	"archive/zip"
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"strings"
	"testing"
)

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// 读取 protobuf 中长度前缀字段（wire type 2）：返回 字段号 → 值列表。
func protoFields(t *testing.T, b []byte) map[uint64][][]byte {
	t.Helper()
	out := map[uint64][][]byte{}
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 || tag&7 != 2 {
			t.Fatalf("非法的 protobuf 标签 %d", tag)
		}
		b = b[n:]
		l, m := binary.Uvarint(b)
		if m <= 0 || int(l) > len(b)-m {
			t.Fatal("非法的 protobuf 长度")
		}
		out[tag>>3] = append(out[tag>>3], b[m:m+int(l)])
		b = b[m+int(l):]
	}
	return out
}

// CRX3（Chrome / Edge 自托管安装包）：Cr24 + 版本 3 + CrxFileHeader（sha256_with_rsa 证明、signed_header_data.crx_id）+ zip；
// 签名覆盖 "CRX3 SignedData\x00" + 头长度 + signed_header_data + zip；扩展 ID 由公钥派生（a–p 编码的 SHA-256 前 16 字节）。
func TestBuildCRX3(t *testing.T) {
	key := testKey(t)
	crx, err := BuildCRX(key, PackageOptions{UpdateURL: "https://paas.example.com/browser/ext/update.xml"})
	if err != nil {
		t.Fatal(err)
	}
	if string(crx[:4]) != "Cr24" || binary.LittleEndian.Uint32(crx[4:8]) != 3 {
		t.Fatalf("CRX 头错误: %x", crx[:8])
	}
	hl := binary.LittleEndian.Uint32(crx[8:12])
	header := crx[12 : 12+hl]
	archive := crx[12+hl:]
	fields := protoFields(t, header)
	proofs := fields[2]
	signed := fields[10000]
	if len(proofs) != 1 || len(signed) != 1 {
		t.Fatalf("头字段: %v", fields)
	}
	proof := protoFields(t, proofs[0])
	pubDER, sig := proof[1][0], proof[2][0]
	wantPub, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if !bytes.Equal(pubDER, wantPub) {
		t.Fatal("证明中的公钥不是签名私钥对应的公钥")
	}
	sum := sha256.Sum256(pubDER)
	if crxID := protoFields(t, signed[0])[1][0]; !bytes.Equal(crxID, sum[:16]) {
		t.Fatalf("crx_id = %x，期望 %x", crxID, sum[:16])
	}
	msg := []byte("CRX3 SignedData\x00")
	var l [4]byte
	binary.LittleEndian.PutUint32(l[:], uint32(len(signed[0])))
	msg = append(append(append(msg, l[:]...), signed[0]...), archive...)
	digest := sha256.Sum256(msg)
	if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], sig); err != nil {
		t.Fatalf("签名校验失败: %v", err)
	}

	id, err := ExtensionID(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if len(id) != 32 || strings.Trim(id, "abcdefghijklmnop") != "" {
		t.Fatalf("扩展 ID 格式错误: %q", id)
	}
	if id[0] != byte('a'+sum[0]>>4) || id[1] != byte('a'+sum[0]&15) {
		t.Fatalf("扩展 ID 编码错误: %q %x", id, sum[:1])
	}

	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	for _, f := range zr.File {
		if f.Name != "manifest.json" {
			continue
		}
		rc, _ := f.Open()
		_ = json.NewDecoder(rc).Decode(&manifest)
		_ = rc.Close()
	}
	if manifest["key"] != base64.StdEncoding.EncodeToString(wantPub) {
		t.Fatal("包内 manifest 应写入公钥（解压加载时扩展 ID 与 crx 一致）")
	}
	if manifest["update_url"] != "https://paas.example.com/browser/ext/update.xml" || manifest["version"] != Version() {
		t.Fatalf("包内 manifest: %v", manifest)
	}
}

func TestParsePrivateKeyAndUpdateXML(t *testing.T) {
	key := testKey(t)
	p8, _ := x509.MarshalPKCS8PrivateKey(key)
	for name, block := range map[string]*pem.Block{
		"pkcs8": {Type: "PRIVATE KEY", Bytes: p8},
		"pkcs1": {Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)},
	} {
		got, err := ParsePrivateKey(pem.EncodeToMemory(block))
		if err != nil || !got.Equal(key) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := ParsePrivateKey([]byte("not a key")); err == nil {
		t.Fatal("非 PEM 应报错")
	}
	small, _ := rsa.GenerateKey(rand.Reader, 1024)
	if _, err := ParsePrivateKey(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(small)})); err == nil {
		t.Fatal("短于 2048 位的密钥应拒绝")
	}
	xml := string(UpdateXML("abcdefghijklmnopabcdefghijklmnop", "https://paas.example.com/browser/ext/extension-0.4.0.crx?a=1&b=2", "0.4.0"))
	for _, want := range []string{`<gupdate xmlns="http://www.google.com/update2/response" protocol="2.0">`, `appid="abcdefghijklmnopabcdefghijklmnop"`,
		`codebase="https://paas.example.com/browser/ext/extension-0.4.0.crx?a=1&amp;b=2"`, `version="0.4.0"`} {
		if !strings.Contains(xml, want) {
			t.Fatalf("update.xml 缺少 %s：%s", want, xml)
		}
	}
}

// 托管存储（chrome.storage.managed）的 schema 必须内嵌，manifest 声明 tabGroups 权限（第 21.10.1、21.10.5 节）。
func TestManifestManagedSchemaAndPermissions(t *testing.T) {
	raw, _ := files.ReadFile("manifest.json")
	var m struct {
		Permissions []string `json:"permissions"`
		Storage     struct {
			ManagedSchema string `json:"managed_schema"`
		} `json:"storage"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(m.Permissions, ","), "tabGroups") {
		t.Fatalf("缺少 tabGroups 权限: %v", m.Permissions)
	}
	schema, err := files.ReadFile(m.Storage.ManagedSchema)
	if err != nil {
		t.Fatalf("managed_schema 未内嵌: %v", err)
	}
	var s struct {
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schema, &s); err != nil || s.Properties["platformUrl"].Type != "string" {
		t.Fatalf("managed_schema 应声明 platformUrl: %s", schema)
	}
}
