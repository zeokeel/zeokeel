package platform

import (
	"encoding/json"
	"strings"
	"testing"
)

// 企业统一部署信息（ADR-475）：platform.browser.policy.get 带 deploy（扩展 ID、更新地址等，由 cmd/zeokeel 按签名私钥设置）；
// 未设置时 available=false 并说明原因。
func TestBrowserDeployView(t *testing.T) {
	old := BrowserExtensionDeploy
	t.Cleanup(func() { BrowserExtensionDeploy = old })
	oldVer := BrowserExtensionVersion
	t.Cleanup(func() { BrowserExtensionVersion = oldVer })
	BrowserExtensionDeploy = BrowserDeployInfo{}
	BrowserExtensionVersion = "0.4.0"
	v := browserDeployView()
	if v["available"] != false || v["reason"] == "" || v["version"] != "0.4.0" {
		t.Fatalf("未配置: %v", v)
	}
	BrowserExtensionDeploy = BrowserDeployInfo{Available: true, ExtensionID: "abcdefghijklmnopabcdefghijklmnop", UpdateURL: "https://p/browser/ext/update.xml",
		CRXURL: "https://p/browser/ext/x.crx", PlatformURL: "https://p"}
	v = browserDeployView()
	if v["available"] != true || v["extensionId"] != "abcdefghijklmnopabcdefghijklmnop" || v["updateUrl"] != "https://p/browser/ext/update.xml" ||
		v["crxUrl"] != "https://p/browser/ext/x.crx" || v["platformUrl"] != "https://p" || v["reason"] != nil {
		t.Fatalf("已配置: %v", v)
	}
	s := &Service{}
	for _, spec := range s.browserSpecs() {
		if spec.ID != "platform.browser.policy.get" {
			continue
		}
		var schema map[string]any
		if err := json.Unmarshal(spec.Output, &schema); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(spec.Output), `"deploy"`) {
			t.Fatalf("policy.get 输出应声明 deploy: %s", spec.Output)
		}
		return
	}
	t.Fatal("没有 platform.browser.policy.get")
}
