package main

import (
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync"

	browserext "github.com/zeokeel/zeokeel/browser-extension"
	"github.com/zeokeel/zeokeel/internal/platform"
)

// 浏览器插件企业统一部署（第 21.10.1 节，ADR-475）：配置 browser.extension_key_file 后，平台用该私钥把内嵌插件
// 打成 CRX3 签名包（首次请求时生成并缓存），并提供 Chrome / Edge 组策略需要的更新清单：
//
//	GET /browser/ext/update.xml          更新清单（ExtensionInstallForcelist / ExtensionSettings 的 update_url）
//	GET /browser/ext/<品牌>-browser-<版本>.crx  签名包
//	GET /browser/ext/deploy.json         给管理端展示的扩展 ID、版本与地址（不含私钥信息）
//
// 三者都是公开静态内容（浏览器下载更新时不带登录态）；扩展 ID 本来就公开在更新清单里。

const browserExtPrefix = "/browser/ext/"

type browserExtDist struct {
	platformURL string
	key         *rsa.PrivateKey
	id          string
	reason      string // 不可用的原因（给管理员看）

	once   sync.Once
	crx    []byte
	crxErr error
}

// newBrowserExtDist 读取签名私钥（失败时记录原因，不阻止启动：其他功能不依赖它）。
func newBrowserExtDist(keyFile, publicURL string) *browserExtDist {
	d := &browserExtDist{platformURL: strings.TrimRight(strings.TrimSpace(publicURL), "/")}
	switch {
	case d.platformURL == "":
		d.reason = "未配置 server.public_url，无法生成更新清单地址"
	case strings.TrimSpace(keyFile) == "":
		d.reason = "未配置插件签名私钥（browser.extension_key_file），只能用安装包手动安装"
	default:
		raw, err := os.ReadFile(keyFile)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				d.reason = "插件签名私钥文件不存在（browser.extension_key_file）"
			} else {
				d.reason = "无法读取插件签名私钥文件（browser.extension_key_file），请检查文件权限"
			}
			break
		}
		key, err := browserext.ParsePrivateKey(raw)
		if err != nil {
			d.reason = "插件签名私钥不可用：" + err.Error()
			break
		}
		id, err := browserext.ExtensionID(&key.PublicKey)
		if err != nil {
			d.reason = "插件签名私钥不可用：" + err.Error()
			break
		}
		d.key, d.id = key, id
	}
	return d
}

// deployInfo 是给管理端展示的公开信息（注入 platform.BrowserExtensionDeploy，随 platform.browser.policy.get 返回）。
func (d *browserExtDist) deployInfo() platform.BrowserDeployInfo {
	if d.key == nil {
		return platform.BrowserDeployInfo{Reason: d.reason, PlatformURL: d.platformURL}
	}
	return platform.BrowserDeployInfo{Available: true, ExtensionID: d.id, UpdateURL: d.updateURL(), CRXURL: d.crxURL(), PlatformURL: d.platformURL}
}

func (d *browserExtDist) updateURL() string { return d.platformURL + browserExtPrefix + "update.xml" }
func (d *browserExtDist) crxURL() string {
	return d.platformURL + browserExtPrefix + browserext.CRXFileName()
}

func (d *browserExtDist) build() ([]byte, error) {
	d.once.Do(func() {
		d.crx, d.crxErr = browserext.BuildCRX(d.key, browserext.PackageOptions{UpdateURL: d.updateURL()})
	})
	return d.crx, d.crxErr
}

func (d *browserExtDist) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "仅支持 GET", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, browserExtPrefix)
	switch name {
	case "deploy.json":
		info := map[string]any{"available": d.key != nil, "version": browserext.Version(), "platformUrl": d.platformURL}
		if d.key != nil {
			info["extensionId"] = d.id
			info["updateUrl"] = d.updateURL()
			info["crxUrl"] = d.crxURL()
		} else {
			info["reason"] = d.reason
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_ = json.NewEncoder(w).Encode(info)
		return
	case "update.xml", browserext.CRXFileName():
	default:
		http.NotFound(w, r)
		return
	}
	if d.key == nil {
		http.Error(w, d.reason, http.StatusNotFound)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	if name == "update.xml" {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		_, _ = w.Write(browserext.UpdateXML(d.id, d.crxURL(), browserext.Version()))
		return
	}
	b, err := d.build()
	if err != nil {
		http.Error(w, "生成插件签名包失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-chrome-extension")
	w.Header().Set("Content-Disposition", `attachment; filename="`+browserext.CRXFileName()+`"`)
	_, _ = w.Write(b)
}
