package brand

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrandConfig(t *testing.T) {
	if ID == "" || Name == "" || ShortName == "" {
		t.Fatalf("品牌标识异常：ID=%q Name=%q ShortName=%q", ID, Name, ShortName)
	}
	for _, v := range []struct{ name, val string }{
		{"Name", Name}, {"MailFrom", MailFrom}, {"TOTPIssuer", TOTPIssuer}, {"WebAuthnRPDisplayName", WebAuthnRPDisplayName},
		{"OAuthClientName", OAuthClientName}, {"AssistantName", AssistantName}, {"DocCreator", DocCreator},
		{"ExtensionName", ExtensionName}, {"DWSAgentProduct", DWSAgentProduct}, {"ILinkBotAgent", ILinkBotAgent}, {"UserAgent", UserAgent},
	} {
		if strings.TrimSpace(v.val) == "" {
			t.Errorf("brand.%s 为空", v.name)
		}
	}
	if !strings.HasPrefix(UserAgent, Name+"-") {
		t.Errorf("UserAgent=%q 应以品牌名 %q 开头", UserAgent, Name)
	}
}

func TestBrandCopyFor(t *testing.T) {
	for _, loc := range Locales() {
		c, err := CopyFor(loc)
		if err != nil {
			t.Fatalf("CopyFor(%s): %v", loc, err)
		}
		if c.Product != Name {
			t.Errorf("%s product=%q 应与 brand.name=%q 一致", loc, c.Product, Name)
		}
		if c.Tagline == "" || c.SubTagline == "" || c.PoweredBy == "" || c.ExtensionName == "" || c.ExtensionPin == "" || c.ExtensionDetect == "" {
			t.Errorf("%s 品牌文案字段不完整：%+v", loc, c)
		}
		if !strings.Contains(c.PoweredBy, Name) || !strings.Contains(c.ExtensionPin, c.ExtensionName) || !strings.Contains(c.ExtensionDetect, c.ExtensionName) {
			t.Errorf("%s 文案应包含品牌名/扩展名：%+v", loc, c)
		}
	}
	if c, err := CopyFor("fr-FR"); err != nil || c.Product != Name {
		t.Errorf("未知语言应回退 zh-CN：%+v %v", c, err)
	}
}

// 编译期注入的 brandJSON 必须与仓库根目录 brands/official/brand.json 一致（防生成物与品牌源不同步）。
func TestBrandJSONMatchesDisk(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "brands", "official", "brand.json")
	disk, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("读取 %s: %v", p, err)
	}
	var a, b any
	if err := json.Unmarshal(disk, &a); err != nil {
		t.Fatalf("%s 非法 JSON: %v", p, err)
	}
	if err := json.Unmarshal([]byte(brandJSON), &b); err != nil {
		t.Fatalf("内嵌 brandJSON 非法 JSON: %v", err)
	}
	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	if string(aj) != string(bj) {
		t.Errorf("内嵌品牌数据与 %s 不一致（重新运行 CMake 配置）", p)
	}
}

// ADR-456：DSL API 组名由品牌固定，反转形式用于 CloudEvents type 与 _meta 键。
func TestBrandAPIGroup(t *testing.T) {
	if APIGroup != "zeokeel.com" {
		t.Fatalf("APIGroup=%q，官方品牌应为 zeokeel.com", APIGroup)
	}
	if APIGroupReversed != "com.zeokeel" {
		t.Fatalf("APIGroupReversed=%q，应为 com.zeokeel", APIGroupReversed)
	}
}
