package platform

// 浏览器插件企业统一部署信息（第 21.10.1 节，ADR-475）：签名私钥只由 cmd/zeokeel 读取（browser.extension_key_file），
// 平台只拿到派生出的公开信息（扩展 ID、更新地址、签名包地址），随 platform.browser.policy.get 返回给管理端展示。

// BrowserDeployInfo 是组策略部署需要的公开信息。
type BrowserDeployInfo struct {
	Available   bool
	Reason      string // 不可用的原因（给管理员看，不含私钥路径）
	ExtensionID string
	UpdateURL   string
	CRXURL      string
	PlatformURL string
}

// BrowserExtensionDeploy 由 cmd/zeokeel 启动时按签名私钥设置（与 BrowserExtensionVersion 相同的注入方式）。
var BrowserExtensionDeploy BrowserDeployInfo

const browserDeployOutSchema = `"deploy":{"type":"object","description":"企业统一部署（组策略）信息：配置插件签名私钥后提供扩展 ID 与更新地址（ADR-475）","properties":{` +
	`"available":{"type":"boolean"},"reason":{"type":"string"},"version":{"type":"string"},"extensionId":{"type":"string"},` +
	`"updateUrl":{"type":"string"},"crxUrl":{"type":"string"},"platformUrl":{"type":"string"}},"required":["available","version"]}`

func browserDeployView() map[string]any {
	d := BrowserExtensionDeploy
	v := map[string]any{"available": d.Available, "version": BrowserExtensionVersion, "platformUrl": d.PlatformURL}
	if !d.Available {
		reason := d.Reason
		if reason == "" {
			reason = "未配置插件签名私钥（browser.extension_key_file），只能用安装包手动安装"
		}
		v["reason"] = reason
		return v
	}
	v["extensionId"] = d.ExtensionID
	v["updateUrl"] = d.UpdateURL
	v["crxUrl"] = d.CRXURL
	return v
}
