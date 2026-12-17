// Package bundle 定义应用导出包（platform.app.export / import，规格第 10.13 节、第 15.2 节）的格式与校验。
//
// v1 导出包是 UTF-8 JSON 文本：{format, app: {key, name}, apiGroup, versionNo, exportedAt, dsl}，其中 dsl 是
// 应用当前发布版本的多文档 YAML（保存时的原始文本，含稳定 ID），不含业务数据与附件；保留为 content 导入的兼容格式。
// v2 导出包（.zeokeel.tar.zst，v2.go）另含每个对象的数据与附件。
package bundle

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// Format 是 v1 导出包的格式标识。
var Format = brand.BundleFormat("v1")

// MaxBytes 是导出包的上限（与 platform.app.import 的 content 上限一致）。
const MaxBytes = 10 << 20

// AppInfo 是导出时的应用信息。
type AppInfo struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

// Bundle 是一个应用导出包。
type Bundle struct {
	Format     string    `json:"format"`
	App        AppInfo   `json:"app"`
	APIGroup   string    `json:"apiGroup"`
	VersionNo  int       `json:"versionNo"`
	ExportedAt time.Time `json:"exportedAt"`
	DSL        string    `json:"dsl"`
}

// New 创建 v1 导出包。
func New(key, name, apiGroup string, versionNo int, dslSource string, at time.Time) *Bundle {
	return &Bundle{Format: Format, App: AppInfo{Key: key, Name: name}, APIGroup: apiGroup, VersionNo: versionNo,
		ExportedAt: at.UTC(), DSL: dslSource}
}

// Encode 序列化导出包。
func Encode(b *Bundle) ([]byte, error) { return json.MarshalIndent(b, "", "  ") }

func invalid(format string, a ...any) error {
	return contract.Errorf(contract.CodeValidationFailed, format, a...)
}

// Decode 解析并校验导出包：格式标识、DSL 可解析且恰有一个 Application 资源。错误为 validation_failed。
func Decode(raw []byte) (*Bundle, error) {
	if len(raw) > MaxBytes {
		return nil, invalid("导出包超过 10 MiB")
	}
	var b Bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, invalid("不是有效的导出包（应为 JSON 文本）: %v", err)
	}
	if b.Format != Format {
		return nil, invalid("不支持的导出包格式 %q（支持 %s）", b.Format, Format)
	}
	if err := checkDSL(b.DSL); err != nil {
		return nil, err
	}
	return &b, nil
}

// checkDSL 校验导出包中的 DSL：可解析且恰有一个 Application 资源。
func checkDSL(src string) error {
	if strings.TrimSpace(src) == "" {
		return invalid("导出包中没有 DSL")
	}
	docs, ds := dsl.Parse([]byte(src))
	if ds.HasErrors() {
		return invalid("导出包中的 DSL 无法解析：%s", ds.Errors().Error())
	}
	apps := 0
	for _, d := range docs {
		if d.Kind() == dsl.KindApplication {
			apps++
		}
	}
	if apps != 1 {
		return invalid("导出包中的 DSL 必须恰有一个 Application 资源（实际 %d 个）", apps)
	}
	return nil
}

// Source 返回导入到应用 key 的 DSL：组名改写为本部署的 apiGroup、应用 key 改写为 key（第 5.2.4 节）。
func (b *Bundle) Source(key, apiGroup string) ([]byte, error) {
	src, ds := dsl.RewriteAPIGroup([]byte(b.DSL), apiGroup)
	if ds.HasErrors() {
		return nil, invalid("改写 DSL 组名失败：%s", ds.Errors().Error())
	}
	src, ds = dsl.RewriteAppKey(src, key)
	if ds.HasErrors() {
		return nil, invalid("改写应用 key 失败：%s", ds.Errors().Error())
	}
	return src, nil
}
