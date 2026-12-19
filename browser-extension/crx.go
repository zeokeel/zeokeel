package browserext

import (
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
	"encoding/xml"
	"errors"
	"fmt"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 企业统一部署（第 21.10.1 节，ADR-475）：用管理员提供的 RSA 私钥把内嵌插件打成 CRX3 签名包，
// 配合自托管的更新清单（update.xml）供 Chrome / Edge 组策略 ExtensionInstallForcelist / ExtensionSettings 强制安装。
// 私钥不进仓库：平台经配置 browser.extension_key_file 读取，构建经 tools/extcrx 的 -key 或环境变量读取。
//
// CRX3 格式（Chromium components/crx_file）：
//
//	"Cr24" | uint32le 3 | uint32le 头长度 | CrxFileHeader（protobuf） | zip
//	CrxFileHeader { repeated AsymmetricKeyProof sha256_with_rsa = 2; bytes signed_header_data = 10000; }
//	AsymmetricKeyProof { bytes public_key = 1; bytes signature = 2; }
//	SignedData { bytes crx_id = 1; }   // crx_id = SHA-256(公钥 DER) 前 16 字节
//	签名 = RSASSA-PKCS1-v1_5(SHA-256("CRX3 SignedData\x00" | uint32le len(signed_header_data) | signed_header_data | zip))

const (
	crxMagic        = "Cr24"
	crxVersion      = 3
	crxSignContext  = "CRX3 SignedData\x00"
	minRSAKeyBits   = 2048
	protoWireBytes  = 2
	fieldProofRSA   = 2
	fieldSignedData = 10000
	fieldPublicKey  = 1
	fieldSignature  = 2
	fieldCrxID      = 1
)

// PackageOptions 是签名包的打包参数。
type PackageOptions struct {
	// UpdateURL 写入包内 manifest 的 update_url（自托管更新清单地址）；为空时不写。
	UpdateURL string
}

// ParsePrivateKey 解析 PEM 编码的 RSA 私钥（PKCS#8 "PRIVATE KEY" 或 PKCS#1 "RSA PRIVATE KEY"，至少 2048 位）。
func ParsePrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("插件签名私钥不是 PEM 格式")
	}
	var key *rsa.PrivateKey
	switch block.Type {
	case "PRIVATE KEY":
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("解析插件签名私钥（PKCS#8）: %w", err)
		}
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("插件签名私钥必须是 RSA 密钥")
		}
		key = rk
	case "RSA PRIVATE KEY":
		k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("解析插件签名私钥（PKCS#1）: %w", err)
		}
		key = k
	default:
		return nil, fmt.Errorf("不支持的插件签名私钥类型 %q（需要 RSA 私钥）", block.Type)
	}
	if key.N.BitLen() < minRSAKeyBits {
		return nil, fmt.Errorf("插件签名私钥只有 %d 位，至少需要 %d 位", key.N.BitLen(), minRSAKeyBits)
	}
	return key, nil
}

// GeneratePrivateKey 生成 PKCS#8 PEM 编码的 2048 位 RSA 私钥（供管理员首次部署时生成）。
func GeneratePrivateKey() ([]byte, error) {
	k, err := rsa.GenerateKey(rand.Reader, minRSAKeyBits)
	if err != nil {
		return nil, fmt.Errorf("生成插件签名私钥: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, fmt.Errorf("编码插件签名私钥: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

func publicKeyDER(pub *rsa.PublicKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, fmt.Errorf("编码插件公钥: %w", err)
	}
	return der, nil
}

// ExtensionID 返回公钥对应的扩展 ID（SHA-256(公钥 DER) 前 16 字节，每 4 位映射到 a–p）。
func ExtensionID(pub *rsa.PublicKey) (string, error) {
	der, err := publicKeyDER(pub)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(der)
	out := make([]byte, 32)
	for i, b := range sum[:16] {
		out[2*i] = 'a' + b>>4
		out[2*i+1] = 'a' + b&0x0f
	}
	return string(out), nil
}

// signedManifest 返回写入公钥（key）与更新地址（update_url）的 manifest：解压加载与 crx 安装的扩展 ID 一致，
// 强制安装后浏览器按 update_url 检查更新。
func signedManifest(pubDER []byte, opts PackageOptions) ([]byte, error) {
	raw, err := files.ReadFile("manifest.json")
	if err != nil {
		return nil, fmt.Errorf("读取插件 manifest: %w", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("解析插件 manifest: %w", err)
	}
	m["key"] = base64.StdEncoding.EncodeToString(pubDER)
	if opts.UpdateURL != "" {
		m["update_url"] = opts.UpdateURL
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("编码插件 manifest: %w", err)
	}
	return append(out, '\n'), nil
}

func protoBytes(field uint64, v []byte) []byte {
	b := binary.AppendUvarint(nil, field<<3|protoWireBytes)
	b = binary.AppendUvarint(b, uint64(len(v)))
	return append(b, v...)
}

// BuildCRX 用私钥把内嵌插件打成 CRX3 签名包。
func BuildCRX(key *rsa.PrivateKey, opts PackageOptions) ([]byte, error) {
	if key == nil {
		return nil, errors.New("缺少插件签名私钥")
	}
	pubDER, err := publicKeyDER(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	manifest, err := signedManifest(pubDER, opts)
	if err != nil {
		return nil, err
	}
	archive, err := buildZipWith(map[string][]byte{"manifest.json": manifest})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(pubDER)
	signedData := protoBytes(fieldCrxID, sum[:16])
	var msg bytes.Buffer
	msg.WriteString(crxSignContext)
	_ = binary.Write(&msg, binary.LittleEndian, uint32(len(signedData)))
	msg.Write(signedData)
	msg.Write(archive)
	digest := sha256.Sum256(msg.Bytes())
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return nil, fmt.Errorf("签名插件包: %w", err)
	}
	proof := append(protoBytes(fieldPublicKey, pubDER), protoBytes(fieldSignature, sig)...)
	header := append(protoBytes(fieldProofRSA, proof), protoBytes(fieldSignedData, signedData)...)
	var out bytes.Buffer
	out.WriteString(crxMagic)
	_ = binary.Write(&out, binary.LittleEndian, uint32(crxVersion))
	_ = binary.Write(&out, binary.LittleEndian, uint32(len(header)))
	out.Write(header)
	out.Write(archive)
	return out.Bytes(), nil
}

// UpdateXML 生成 Chrome / Edge 的更新清单（gupdate 协议 2.0）。
func UpdateXML(appID, codebase, version string) []byte {
	esc := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
		`<gupdate xmlns="http://www.google.com/update2/response" protocol="2.0">` + "\n" +
		`  <app appid="` + esc(appID) + `">` + "\n" +
		`    <updatecheck codebase="` + esc(codebase) + `" version="` + esc(version) + `" />` + "\n" +
		`  </app>` + "\n" +
		`</gupdate>` + "\n")
}

// CRXFileName 是签名包的文件名（品牌标识 + 版本，平台下载地址与构建产物同名）。
func CRXFileName() string { return brand.ID + "-browser-" + Version() + ".crx" }
