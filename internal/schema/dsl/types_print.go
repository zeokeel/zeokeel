package dsl

// PrintTemplate 是打印模板（第 5.22 节，ADR-087）：服务端用 Go html/template 渲染为 HTML，浏览器打印。
type PrintTemplate struct {
	Header
	Spec PrintTemplateSpec `json:"spec" jsonschema:"required"`
}

// PrintTemplateSpec 是 PrintTemplate.spec。
type PrintTemplateSpec struct {
	Object string `json:"object" jsonschema:"required" jsonschema_description:"打印的对象"`
	// Mode：record 每条记录一份（记录之间分页）；list 所有选中记录渲染在一份中（.records），如标签、清单。
	Mode   string      `json:"mode,omitempty" jsonschema:"enum=record,enum=list" jsonschema_description:"默认 record"`
	Paper  *PrintPaper `json:"paper,omitempty"`
	Expand []string    `json:"expand,omitempty" jsonschema:"maxItems=5" jsonschema_description:"展开的关联字段（ref），模板中写 .record.<字段>.<目标字段>"`
	Lines  []string    `json:"lines,omitempty" jsonschema:"maxItems=5" jsonschema_description:"读取的组成关系（明细），模板中写 .lines.<关系名>"`
	CSS    string      `json:"css,omitempty" jsonschema:"maxLength=16384" jsonschema_description:"样式；不能 @import，url() 只能是 data: 地址"`
	Body   string      `json:"body" jsonschema:"required,maxLength=65536" jsonschema_description:"Go html/template 模板"`
	// Watermark 是水印文本模板（可用 .user .now）。
	Watermark string   `json:"watermark,omitempty" jsonschema:"maxLength=200"`
	Roles     []string `json:"roles,omitempty" jsonschema_description:"只对这些角色显示入口；不放宽读权限"`
}

// PrintPaper 是纸张设置。
type PrintPaper struct {
	Size        string `json:"size,omitempty" jsonschema:"pattern=^(A3|A4|A5|Letter|[0-9]+(\\.[0-9])?x[0-9]+(\\.[0-9])?mm)$" jsonschema_description:"A4、A5、A3、Letter 或 <宽>x<高>mm，默认 A4"`
	Orientation string `json:"orientation,omitempty" jsonschema:"enum=portrait,enum=landscape"`
	Margin      string `json:"margin,omitempty" jsonschema:"pattern=^[0-9]+(\\.[0-9])?mm( [0-9]+(\\.[0-9])?mm)*$" jsonschema_description:"CSS margin 写法，单位 mm，如 12mm 10mm"`
}

// PrintMode 返回模式（默认 record）。
func (s PrintTemplateSpec) PrintMode() string {
	if s.Mode == "" {
		return "record"
	}
	return s.Mode
}

// PrintFuncNames 是打印模板可用的函数（与 internal/data/printtpl 的函数表一致，由该包的测试核对）。
var PrintFuncNames = []string{"date", "datetime", "money", "number", "percent", "rmb", "label", "seq", "sum",
	"default", "link", "barcode", "qrcode", "pagebreak"}
