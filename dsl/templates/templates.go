// Package templates 内嵌内置应用模板（规格第 1.4.1 节 "应用模板"、第 3.7 节、第 18 章 M2 / M3 验收）：
// crm（客户、联系人、商机、商机明细、跟进记录）、oa（请假、报销、用印），以及模板库中的费用报销、采购申请、
// 固定资产、IT 工单、项目与任务、招聘与入职、合同管理、库存、访客登记、质量巡检（第 14.8 节模板库）。
// 每个模板目录另有元数据 template.yaml（不是 DSL 资源，由 Meta / List 返回）与示例数据 samples/<对象名>.yaml
// （由 Samples 返回，格式见第 14.8.1 节）。
//
// 每个模板是一个与 zeokeel dsl export 导出格式一致的目录（第 5.3.3 节），使用占位组名
// paas.example.com 书写，不带稳定 ID。platform.app.create 的 template 参数取 Names() 中的名字，
// 用 Source 取得多文档 YAML 后按第 5.2.4 节改写组名（dsl.RewriteAPIGroup）、保存草稿时生成稳定 ID
// （dsl.AssignIDs），再按第 6.19.1 节第 6 步首次发布。
package templates

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
)

//go:embed */*.yaml */*/*.yaml
var files embed.FS

// ErrNotFound 表示没有该名字的内置模板。
var ErrNotFound = errors.New("内置模板不存在")

// layout 是导出目录中各部分的顺序（第 5.3.2 节的 kind 顺序）。
var layout = []string{
	"application.yaml", "objects", "roles", "workflows", "approvals", "actions", "scripts",
	"forms", "views", "navigation.yaml", "prompts", "connectors", "postings", "conversions",
	"inbounds", "publicforms", "printtemplates",
}

// Names 返回全部内置模板名（按字母序）。模板名即模板中 Application 的 metadata.name。
func Names() []string {
	ents, _ := fs.ReadDir(files, ".")
	out := make([]string, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// Source 返回模板 name 的全部资源，拼接为一个多文档 YAML（"---" 分隔）：先 Application，其余按
// 第 5.3.2 节的 kind 顺序、同一 kind 内按文件名排序。组名为占位组名 paas.example.com。
func Source(name string) ([]byte, error) { return SourceFS(files, name) }

// FS 返回内嵌的模板文件系统（根下每个目录一个模板）。
func FS() fs.FS { return files }

// checkName 检查 fsys 中存在模板目录 name。
func checkName(fsys fs.FS, name string) error {
	if name == "" || strings.ContainsAny(name, "/.\\") {
		return fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	if fi, err := fs.Stat(fsys, name); err != nil || !fi.IsDir() {
		return fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	return nil
}

// SourceFS 同 Source，从 fsys 读取（template.yaml 与 samples/ 不是 DSL 资源，不包含在内）。
func SourceFS(fsys fs.FS, name string) ([]byte, error) {
	if err := checkName(fsys, name); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	add := func(p string) error {
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return fmt.Errorf("读取模板文件 %s: %w", p, err)
		}
		if buf.Len() > 0 {
			buf.WriteString("---\n")
		}
		buf.Write(b)
		if len(b) > 0 && b[len(b)-1] != '\n' {
			buf.WriteByte('\n')
		}
		return nil
	}
	for _, part := range layout {
		p := path.Join(name, part)
		if strings.HasSuffix(part, ".yaml") {
			if _, err := fs.Stat(fsys, p); err != nil {
				continue
			}
			if err := add(p); err != nil {
				return nil, err
			}
			continue
		}
		ents, err := fs.ReadDir(fsys, p)
		if err != nil {
			continue // 目录不存在：该 kind 没有资源
		}
		for _, e := range ents { // ReadDir 已按文件名排序
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".yaml") {
				if err := add(path.Join(p, e.Name())); err != nil {
					return nil, err
				}
			}
		}
	}
	return buf.Bytes(), nil
}

// Category 是模板的部门分类（第 14.8.1 节）。
type Category struct {
	Code  string `json:"code"`
	Title string `json:"title"`
}

var categories = []Category{
	{"sales", "销售与客户"}, {"admin", "行政办公"}, {"finance", "财务"}, {"procurement", "采购与供应链"},
	{"hr", "人力资源"}, {"it", "IT 服务"}, {"project", "项目管理"}, {"quality", "生产与质量"},
}

// Categories 返回全部分类（按显示顺序）。
func Categories() []Category { return append([]Category(nil), categories...) }

// ErrNoMeta 表示模板目录中没有 template.yaml。
var ErrNoMeta = errors.New("模板缺少 template.yaml")

// Screenshot 是截图位：文件在 web/apps/console/public/template-shots/<name>/ 下，只写文件名（PNG，第 14.8.1 节）。
// Page 是截图生成脚本打开的应用站点页面（相对正式版站点 /a/<app>/，格式见 SplitShotPage）。
type Screenshot struct {
	File    string `json:"file" yaml:"file"`
	Caption string `json:"caption" yaml:"caption"`
	Page    string `json:"page,omitempty" yaml:"page"`
}

var shotPageRe = regexp.MustCompile(`^(?:(views)/([a-z][a-z0-9_]*)|(objects)/([a-z][a-z0-9_]*)(/new|/:first)?|(approvals))$`)

// SplitShotPage 解析截图位的 page（第 14.8.1 节），返回页面类别与目标名：
// views/<视图> → ("view", 视图)；objects/<对象> → ("list", 对象)；objects/<对象>/new → ("new", 对象)；
// objects/<对象>/:first → ("record", 对象，示例数据中的第一条记录)；approvals → ("approvals", "")。格式不对时返回空串。
func SplitShotPage(page string) (kind, target string) {
	m := shotPageRe.FindStringSubmatch(page)
	switch {
	case m == nil:
		return "", ""
	case m[1] != "":
		return "view", m[2]
	case m[6] != "":
		return "approvals", ""
	case m[5] == "/new":
		return "new", m[4]
	case m[5] == "/:first":
		return "record", m[4]
	default:
		return "list", m[4]
	}
}

// Meta 是模板元数据 template.yaml（第 14.8.1 节）。scope / scopeDetail 不在此处，由平台解析 DSL 计算。
type Meta struct {
	Name        string       `json:"name" yaml:"name"`
	Title       string       `json:"title" yaml:"title"`
	Summary     string       `json:"summary" yaml:"summary"`
	Description string       `json:"description" yaml:"description"`
	Category    string       `json:"category" yaml:"category"`
	Industries  []string     `json:"industries" yaml:"industries"`
	Departments []string     `json:"departments,omitempty" yaml:"departments"`
	Tags        []string     `json:"tags" yaml:"tags"`
	Icon        string       `json:"icon" yaml:"icon"`
	Color       string       `json:"color" yaml:"color"`
	Complexity  string       `json:"complexity" yaml:"complexity"`
	Screenshots []Screenshot `json:"screenshots" yaml:"screenshots"`
	Samples     bool         `json:"samples" yaml:"samples"`
}

var (
	industries   = []string{"general", "manufacturing", "services", "retail", "construction"}
	complexities = []string{"basic", "standard", "advanced"}
	colorRe      = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
)

// ReadMeta 读取并校验 fsys 中模板 name 的 template.yaml（严格解析：未知键报错）。
// 模板不存在返回 ErrNotFound；没有 template.yaml 返回 ErrNoMeta。
func ReadMeta(fsys fs.FS, name string) (Meta, error) {
	if err := checkName(fsys, name); err != nil {
		return Meta{}, err
	}
	b, err := fs.ReadFile(fsys, path.Join(name, "template.yaml"))
	if err != nil {
		return Meta{}, fmt.Errorf("%w: %s", ErrNoMeta, name)
	}
	var m Meta
	if err := yaml.UnmarshalWithOptions(b, &m, yaml.Strict()); err != nil {
		return Meta{}, fmt.Errorf("模板 %s 的 template.yaml 格式错误: %w", name, err)
	}
	bad := func(format string, a ...any) (Meta, error) {
		return Meta{}, fmt.Errorf("模板 %s 的 template.yaml："+format, append([]any{name}, a...)...)
	}
	cats := map[string]bool{}
	for _, c := range categories {
		cats[c.Code] = true
	}
	switch {
	case m.Name != name:
		return bad("name %q 应等于目录名", m.Name)
	case m.Title == "":
		return bad("缺少 title")
	case m.Summary == "" || utf8.RuneCountInString(m.Summary) > 60:
		return bad("summary 应为 1–60 个字符")
	case strings.TrimSpace(m.Description) == "":
		return bad("缺少 description")
	case !cats[m.Category]:
		return bad("未知分类 %q", m.Category)
	case m.Icon == "":
		return bad("缺少 icon")
	case !colorRe.MatchString(m.Color):
		return bad("color %q 应为 #RRGGBB", m.Color)
	case !slices.Contains(complexities, m.Complexity):
		return bad("complexity %q 应为 basic / standard / advanced", m.Complexity)
	}
	for _, in := range m.Industries {
		if !slices.Contains(industries, in) {
			return bad("未知行业 %q", in)
		}
	}
	for _, s := range m.Screenshots {
		if s.File == "" || path.Base(s.File) != s.File || strings.Contains(s.File, "..") {
			return bad("截图位 %+v 应只写文件名", s)
		}
		if k, _ := SplitShotPage(s.Page); s.Page != "" && k == "" {
			return bad("截图位 %s 的 page %q 应为 views/<视图>、objects/<对象>[/new|/:first] 或 approvals", s.File, s.Page)
		}
	}
	return m, nil
}

// MetaOf 读取内嵌模板 name 的元数据。
func MetaOf(name string) (Meta, error) { return ReadMeta(files, name) }

// HasSamples 报告 fsys 中模板 name 是否带示例数据（samples/ 下至少一个 .yaml 文件）。
func HasSamples(fsys fs.FS, name string) bool {
	ents, err := fs.ReadDir(fsys, path.Join(name, "samples"))
	if err != nil {
		return false
	}
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".yaml") {
			return true
		}
	}
	return false
}

// List 返回全部内嵌模板的元数据：按分类顺序，同一分类内按模板名排序。
func List() ([]Meta, error) {
	order := map[string]int{}
	for i, c := range categories {
		order[c.Code] = i
	}
	var out []Meta
	for _, n := range Names() {
		m, err := MetaOf(n)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if order[out[i].Category] != order[out[j].Category] {
			return order[out[i].Category] < order[out[j].Category]
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// Sample 是一条示例记录：ID 为模板内唯一的示例 ID（"_id"，可省略），Fields 为其余字段（原样，未解析引用与相对日期）。
type Sample struct {
	ID     string
	Fields map[string]any
}

// Samples 返回模板 name 的示例数据，键为对象名（第 14.8.1 节 samples/<对象名>.yaml）。
func Samples(name string) (map[string][]Sample, error) {
	if _, err := Source(name); err != nil {
		return nil, err
	}
	out := map[string][]Sample{}
	ents, err := fs.ReadDir(files, path.Join(name, "samples"))
	if err != nil {
		return out, nil // 没有示例数据
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		b, err := fs.ReadFile(files, path.Join(name, "samples", e.Name()))
		if err != nil {
			return nil, err
		}
		var recs []map[string]any
		if err := yaml.Unmarshal(b, &recs); err != nil {
			return nil, fmt.Errorf("模板 %s 的示例数据 %s 格式错误: %w", name, e.Name(), err)
		}
		obj := strings.TrimSuffix(e.Name(), ".yaml")
		for _, r := range recs {
			s := Sample{Fields: map[string]any{}}
			for k, v := range r {
				if k == "_id" {
					s.ID, _ = v.(string)
					continue
				}
				s.Fields[k] = v
			}
			out[obj] = append(out[obj], s)
		}
	}
	return out, nil
}

// SampleRef 报告示例值 v 是否是对另一条示例记录的引用（"@<_id>"），返回被引用的示例 ID。
func SampleRef(v any) (string, bool) {
	s, ok := v.(string)
	if !ok || len(s) < 2 || s[0] != '@' {
		return "", false
	}
	return s[1:], true
}

var relDateRe = regexp.MustCompile(`^\$(today|now)(?:([+-])(\d+)([dhm]?))?$`)

// relYearRe：$year±N 为应用时区当前年份加减 N（整数），用于按年度的示例（如预算）。
var relYearRe = regexp.MustCompile(`^\$year(?:([+-])(\d+))?$`)

// ResolveSampleValue 把示例值中的相对时间换算为绝对值（第 14.8.1 节）：
// "$today" / "$today±N"（N 天）→ 应用时区的日期 YYYY-MM-DD；"$now" / "$now±N[d|h|m]"（省略单位为天）→ RFC 3339；
// "$year" / "$year±N" → 应用时区的年份（整数）。
// 其他值原样返回；数组逐项换算。引用（"@<_id>"）不在此处处理。
func ResolveSampleValue(v any, now time.Time, loc *time.Location) (any, error) {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i := range x {
			r, err := ResolveSampleValue(x[i], now, loc)
			if err != nil {
				return nil, err
			}
			out[i] = r
		}
		return out, nil
	case string:
		if !strings.HasPrefix(x, "$") {
			return x, nil
		}
		if y := relYearRe.FindStringSubmatch(x); y != nil {
			n, _ := strconv.Atoi(y[2])
			if y[1] == "-" {
				n = -n
			}
			return now.In(loc).Year() + n, nil
		}
		m := relDateRe.FindStringSubmatch(x)
		if m == nil {
			return nil, fmt.Errorf("示例值 %q 不是合法的相对时间（$today±N、$now±N[d|h|m] 或 $year±N）", x)
		}
		n := 0
		if m[3] != "" {
			n, _ = strconv.Atoi(m[3])
			if m[2] == "-" {
				n = -n
			}
		}
		t := now.In(loc)
		if m[1] == "today" {
			if m[4] != "" && m[4] != "d" {
				return nil, fmt.Errorf("示例值 %q：$today 只能按天偏移", x)
			}
			return t.AddDate(0, 0, n).Format(time.DateOnly), nil
		}
		switch m[4] {
		case "h":
			t = t.Add(time.Duration(n) * time.Hour)
		case "m":
			t = t.Add(time.Duration(n) * time.Minute)
		default:
			t = t.AddDate(0, 0, n)
		}
		return t.Truncate(time.Minute).Format(time.RFC3339), nil
	}
	return v, nil
}
