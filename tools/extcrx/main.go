// Command extcrx 用管理员提供的 RSA 私钥把浏览器插件打成 CRX3 签名包，供企业经组策略统一部署（第 21.10.1 节，ADR-475）。
//
// 用法（仓库根目录）：
//
//	go run ./tools/extcrx -genkey <私钥文件>                      # 首次部署：生成 2048 位 RSA 私钥（0600，不覆盖已有文件）
//	go run ./tools/extcrx [-key <私钥文件>] [-out <目录>] [-update-url <https://平台/browser/ext/update.xml>]
//
// 私钥不进仓库：-key 缺省时读取环境变量 <品牌前缀>BROWSER__EXTENSION_KEY_FILE（与平台配置 browser.extension_key_file 同一变量）；
// 都没有时跳过打包并说明（退出码 0），构建不因此失败。给出 -update-url 时同时生成 update.xml（codebase 为同目录下的 crx）。
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	browserext "github.com/zeokeel/zeokeel/browser-extension"
	"github.com/zeokeel/zeokeel/internal/brand"
)

// envKeyFile 是私钥文件路径的环境变量（平台配置 browser.extension_key_file 的环境变量形式）。
var envKeyFile = brand.EnvPrefix + "BROWSER__EXTENSION_KEY_FILE"

type options struct {
	key       string
	out       string
	updateURL string
	genKey    string
}

func main() {
	var o options
	flag.StringVar(&o.key, "key", "", "插件签名私钥（PEM，RSA ≥ 2048 位）；缺省读取环境变量 "+envKeyFile)
	flag.StringVar(&o.out, "out", "browser-extension/dist", "输出目录")
	flag.StringVar(&o.updateURL, "update-url", "", "写入包内 manifest 的更新清单地址；给出时同时生成 update.xml")
	flag.StringVar(&o.genKey, "genkey", "", "生成新的签名私钥到该文件后退出")
	flag.Parse()
	if o.key == "" {
		o.key = os.Getenv(envKeyFile)
	}
	if err := run(o, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "extcrx:", err)
		os.Exit(1)
	}
}

func run(o options, w io.Writer) error {
	if o.genKey != "" {
		return genKey(o.genKey, w)
	}
	if strings.TrimSpace(o.key) == "" {
		_, err := fmt.Fprintf(w, "未提供插件签名私钥（-key 或环境变量 %s），跳过 crx 打包。\n"+
			"首次部署可用 go run ./tools/extcrx -genkey <文件> 生成私钥，妥善保管，不要提交到仓库。\n", envKeyFile)
		return err
	}
	raw, err := os.ReadFile(o.key)
	if err != nil {
		return fmt.Errorf("读取插件签名私钥: %w", err)
	}
	key, err := browserext.ParsePrivateKey(raw)
	if err != nil {
		return err
	}
	id, err := browserext.ExtensionID(&key.PublicKey)
	if err != nil {
		return err
	}
	crx, err := browserext.BuildCRX(key, browserext.PackageOptions{UpdateURL: o.updateURL})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(o.out, 0o755); err != nil {
		return fmt.Errorf("创建输出目录: %w", err)
	}
	crxPath := filepath.Join(o.out, browserext.CRXFileName())
	if err := os.WriteFile(crxPath, crx, 0o644); err != nil {
		return fmt.Errorf("写入 crx: %w", err)
	}
	if _, err := fmt.Fprintf(w, "签名包：%s\n扩展 ID：%s\n版本：%s\n", crxPath, id, browserext.Version()); err != nil {
		return err
	}
	if o.updateURL == "" {
		return nil
	}
	base := o.updateURL[:strings.LastIndex(o.updateURL, "/")+1]
	xmlPath := filepath.Join(o.out, "update.xml")
	if err := os.WriteFile(xmlPath, browserext.UpdateXML(id, base+browserext.CRXFileName(), browserext.Version()), 0o644); err != nil {
		return fmt.Errorf("写入 update.xml: %w", err)
	}
	_, err = fmt.Fprintf(w, "更新清单：%s（把 crx 与 update.xml 放到 %s 下）\n", xmlPath, base)
	return err
}

func genKey(path string, w io.Writer) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s 已存在，不覆盖（换私钥会改变扩展 ID，已部署的浏览器需要重新下发策略）", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("检查私钥文件: %w", err)
	}
	pemBytes, err := browserext.GeneratePrivateKey()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("创建私钥文件: %w", err)
	}
	if _, err := f.Write(pemBytes); err != nil {
		_ = f.Close()
		return fmt.Errorf("写入私钥文件: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("写入私钥文件: %w", err)
	}
	_, err = fmt.Fprintf(w, "已生成插件签名私钥：%s（权限 0600）。请妥善保管并备份：换私钥会改变扩展 ID。\n", path)
	return err
}
