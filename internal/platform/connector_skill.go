package platform

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
)

// 随连接器提供的技能（第 23.5.3.2 节，ADR-419）：
//
//   - 官方技能原样使用：构建时按 sources.lock 下载厂商官方仓库的 skills 目录（固定到与程序同一版本、校验 sha256），
//     原样放进包内 skills/<官方目录>/（SKILL.md 与 references/ 等），正文不做任何修改，随官方版本一起升级。
//   - 平台只写两份短文件：skills.yaml（选用哪些官方技能、给员工看的中文名）与 platform-overlay.md（平台附加说明）；
//     load_skill 时附加说明拼在官方正文之前，二者冲突时以平台规则为准。
//   - 真正的约束是结构性的：凭据只在 connector_run 里注入，对外动作被转到 connector_send 由员工确认，
//     即使模型照着官方原文操作也绕不过确认（ADR-401、403、405）。
//   - guide.md 是平台写的"总览"技能（名称固定 overview）。
//   - 技能随连接器包导入、随当前版本切换，不进 platform.skill 表；对外标识 "<连接器>/<名称>"（如 lark/im），
//     官方技能里引用的文件用 "<连接器>/<名称>/<相对路径>"（如 lark/im/references/x.md）读取。

const (
	connectorSkillsDir     = "skills"
	connectorSkillsIndex   = "skills.yaml"
	connectorSkillOverlay  = "platform-overlay.md"
	connectorSkillFile     = "SKILL.md"
	connectorSkillOverview = "overview"
	connectorSkillMax      = 256 << 10 // 官方单个 SKILL.md / 参考文件的上限（钉钉 AI 表格约 68 KB）
	connectorOverlayMax    = 8 << 10
	connectorSkillMaxCount = 40
	connectorSkillTitleMax = 30
	connectorSkillDescMax  = 300 // 官方说明较长：系统提示里截断显示
)

var (
	connectorSkillNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	connectorSkillDirRe  = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	// 官方技能里引用的文件：相对路径，只允许 .md，不含 ".." 与隐藏文件
	connectorSkillRefRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*){0,4}\.md$`)
)

// ConnectorSkill 是连接器包里的一个技能（不含正文）。
type ConnectorSkill struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	// Dir 是官方技能目录名（skills/<Dir>/SKILL.md）；总览为空。
	Dir     string `json:"-"`
	Source  string `json:"source,omitempty"`
	License string `json:"license,omitempty"`
}

// connectorSkillsSpec 是包内 skills.yaml：平台选用的官方技能（官方原文不改）。
type connectorSkillsSpec struct {
	// Title 只用于随基础镜像提供的工具技能（ADR-459，工具的显示名）；连接器技能用 manifest 的 title。
	Title   string `yaml:"title"`
	Source  string `yaml:"source"`
	License string `yaml:"license"`
	Skills  []struct {
		Name  string `yaml:"name"`
		Dir   string `yaml:"dir"`
		Title string `yaml:"title"`
	} `yaml:"skills"`
}

// ConnectorSkillKey 返回技能的对外标识 "<连接器>/<名称>"（load_skill 与界面用）。
func ConnectorSkillKey(connector, name string) string { return connector + "/" + name }

// ParseConnectorSkillKey 拆分 "<连接器>/<名称>"；不是这种形式时 ok = false（按平台技能处理）。
// 带引用文件的 "<连接器>/<名称>/<相对路径>" 用 ParseConnectorSkillRef。
func ParseConnectorSkillKey(key string) (connector, name string, ok bool) {
	c, n, _, ok := ParseConnectorSkillRef(key)
	if !ok || strings.Count(key, "/") != 1 {
		return "", "", false
	}
	return c, n, true
}

// ParseConnectorSkillRef 拆分 "<连接器>/<名称>[/<相对路径>]"。
func ParseConnectorSkillRef(key string) (connector, name, ref string, ok bool) {
	c, rest, found := strings.Cut(key, "/")
	if !found || !connectorNameRe.MatchString(c) {
		return "", "", "", false
	}
	n, r, hasRef := strings.Cut(rest, "/")
	if !connectorSkillNameRe.MatchString(n) {
		return "", "", "", false
	}
	if hasRef && (n == connectorSkillOverview || !connectorSkillRefRe.MatchString(r) || strings.Contains(r, "..")) {
		return "", "", "", false
	}
	return c, n, r, true
}

// splitSkillFrontMatter 拆出 "---" 包围的 YAML 头部与正文。
func splitSkillFrontMatter(b []byte) (head, body []byte, ok bool) {
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(b, []byte("---\n")) {
		return nil, nil, false
	}
	rest := b[4:]
	end := bytes.Index(rest, []byte("\n---\n"))
	if end < 0 {
		if bytes.HasSuffix(rest, []byte("\n---")) {
			return rest[:len(rest)-4], nil, true
		}
		return nil, nil, false
	}
	return rest[:end], rest[end+5:], true
}

// parseOfficialSkill 读取官方 SKILL.md 的头部（name、description；其余字段忽略），dir 必须与 name 一致。
func parseOfficialSkill(b []byte, dir string) (name, desc string, err error) {
	if len(b) > connectorSkillMax {
		return "", "", fmt.Errorf("不能超过 %d KB", connectorSkillMax>>10)
	}
	head, body, ok := splitSkillFrontMatter(b)
	if !ok {
		return "", "", fmt.Errorf("缺少以 --- 包围的头部（name、description）")
	}
	var h struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal(head, &h); err != nil {
		return "", "", fmt.Errorf("头部格式错误: %s", yaml.FormatError(err, false, false))
	}
	h.Name, h.Description = strings.TrimSpace(h.Name), strings.Join(strings.Fields(h.Description), " ")
	switch {
	case h.Name != dir:
		return "", "", fmt.Errorf("name（%s）必须与目录名（%s）一致", h.Name, dir)
	case h.Description == "":
		return "", "", fmt.Errorf("缺少 description")
	case strings.TrimSpace(string(body)) == "":
		return "", "", fmt.Errorf("正文为空")
	}
	return h.Name, h.Description, nil
}

// inspectConnectorSkills 读取并校验包内 skills.yaml 与它选用的官方技能（没有 skills.yaml 时返回空）。
// 任一项不合法即返回错误（整包拒绝）。
func inspectConnectorSkills(root *os.Root) ([]ConnectorSkill, error) {
	b, err := root.ReadFile(connectorSkillsIndex)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取 skills.yaml 失败: %w", err)
	}
	var spec connectorSkillsSpec
	if err := yaml.UnmarshalWithOptions(b, &spec, yaml.Strict()); err != nil {
		return nil, fmt.Errorf("skills.yaml 格式错误: %s", yaml.FormatError(err, false, false))
	}
	if len(spec.Skills) > connectorSkillMaxCount {
		return nil, fmt.Errorf("skills.yaml 最多选用 %d 个技能", connectorSkillMaxCount)
	}
	if ov, err := root.ReadFile(connectorSkillOverlay); err != nil || strings.TrimSpace(string(ov)) == "" {
		return nil, fmt.Errorf("有 skills.yaml 时必须带 %s（平台附加说明）", connectorSkillOverlay)
	} else if len(ov) > connectorOverlayMax {
		return nil, fmt.Errorf("%s 不能超过 8 KB", connectorSkillOverlay)
	}
	seen := map[string]bool{}
	out := make([]ConnectorSkill, 0, len(spec.Skills))
	for i, s := range spec.Skills {
		where := fmt.Sprintf("skills.yaml 第 %d 项", i+1)
		switch {
		case !connectorSkillNameRe.MatchString(s.Name):
			return nil, fmt.Errorf("%s：name 必须是小写字母开头的字母、数字或连字符（≤32 位），当前为 %q", where, s.Name)
		case s.Name == connectorSkillOverview:
			return nil, fmt.Errorf("%s：overview 是保留名称（总览技能就是 guide.md）", where)
		case seen[s.Name]:
			return nil, fmt.Errorf("%s：name %s 重复", where, s.Name)
		case !connectorSkillDirRe.MatchString(s.Dir):
			return nil, fmt.Errorf("%s：dir 不合法（%q）", where, s.Dir)
		case strings.TrimSpace(s.Title) == "" || utf8.RuneCountInString(s.Title) > connectorSkillTitleMax:
			return nil, fmt.Errorf("%s：title 必填，不超过 %d 字", where, connectorSkillTitleMax)
		}
		seen[s.Name] = true
		rel := path.Join(connectorSkillsDir, s.Dir, connectorSkillFile)
		sb, err := root.ReadFile(rel)
		if err != nil {
			return nil, fmt.Errorf("%s：缺少 %s", where, rel)
		}
		_, desc, err := parseOfficialSkill(sb, s.Dir)
		if err != nil {
			return nil, fmt.Errorf("%s：%v", rel, err)
		}
		out = append(out, ConnectorSkill{
			Name: s.Name, Title: strings.TrimSpace(s.Title), Description: truncRunes(desc, connectorSkillDescMax),
			Dir: s.Dir, Source: strings.TrimSpace(spec.Source), License: strings.TrimSpace(spec.License),
		})
	}
	return out, nil
}

// overviewSkill 是由 guide.md 生成的总览技能。
func (p ConnectorPackage) overviewSkill() ConnectorSkill {
	t := p.Manifest.Title
	return ConnectorSkill{
		Name: connectorSkillOverview, Title: t + "使用总览",
		Description: "第一次用" + t + "先读：命令写法、哪些要整批确认后发送、出错怎么办，以及" + t + "各项技能的目录",
		License:     p.Manifest.License,
	}
}

// SkillIndex 返回本连接器的全部技能：总览（guide.md 存在时）在前，其余按 skills.yaml 的顺序。
func (p ConnectorPackage) SkillIndex() []ConnectorSkill {
	if p.Manifest == nil {
		return nil
	}
	out := make([]ConnectorSkill, 0, len(p.Skills)+1)
	if p.Dir != "" {
		if fi, err := os.Stat(path.Join(p.Dir, path.Base(p.Manifest.Guide))); err == nil && fi.Mode().IsRegular() {
			out = append(out, p.overviewSkill())
		}
	}
	return append(out, p.Skills...)
}

func (p ConnectorPackage) skillByName(name string) (ConnectorSkill, bool) {
	for _, s := range p.Skills {
		if s.Name == name {
			return s, true
		}
	}
	return ConnectorSkill{}, false
}

// ReadSkill 读取一个技能交给助理的全文：总览读 guide.md；官方技能为"平台附加说明 + 官方 SKILL.md 原文"。
func (p ConnectorPackage) ReadSkill(name string) (string, ConnectorSkill, error) {
	return p.ReadSkillRef(name, "")
}

// ReadSkillRef 读取技能全文，或（ref 非空时）官方技能目录里引用的文件（同样先附平台附加说明的一句提醒）。
func (p ConnectorPackage) ReadSkillRef(name, ref string) (string, ConnectorSkill, error) {
	if p.Manifest == nil || p.Dir == "" {
		return "", ConnectorSkill{}, fmt.Errorf("连接器不可用")
	}
	root, err := os.OpenRoot(p.Dir)
	if err != nil {
		return "", ConnectorSkill{}, fmt.Errorf("打开连接器目录失败: %w", err)
	}
	defer root.Close()
	if name == connectorSkillOverview && ref == "" {
		b, err := root.ReadFile(path.Base(p.Manifest.Guide))
		if err != nil {
			return "", ConnectorSkill{}, fmt.Errorf("%s没有使用总览", p.Manifest.Title)
		}
		return string(b), p.overviewSkill(), nil
	}
	sk, ok := p.skillByName(name)
	if !ok {
		return "", ConnectorSkill{}, fmt.Errorf("%s连接器没有这个技能", p.Manifest.Title)
	}
	body, err := readOverlaidSkill(root, p.Manifest.Title, sk, ref)
	if err != nil {
		return "", ConnectorSkill{}, err
	}
	return body, sk, nil
}

// readOverlaidSkill 读取"平台附加说明 + 官方原文"（连接器技能与工具技能共用，ADR-419、459）：
// ref 为空读官方 SKILL.md，否则读官方技能目录里引用的 .md 文件。
func readOverlaidSkill(root *os.Root, title string, sk ConnectorSkill, ref string) (string, error) {
	overlay, err := root.ReadFile(connectorSkillOverlay)
	if err != nil {
		return "", fmt.Errorf("缺少平台附加说明: %w", err)
	}
	file := connectorSkillFile
	if ref != "" {
		if !connectorSkillRefRe.MatchString(ref) || strings.Contains(ref, "..") {
			return "", fmt.Errorf("没有这个文件")
		}
		file = ref
	}
	f := path.Join(connectorSkillsDir, sk.Dir, file)
	fi, err := root.Stat(f)
	if err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s 技能里没有 %s: %w", sk.Title, file, fs.ErrNotExist)
	}
	if fi.Size() > connectorSkillMax {
		return "", fmt.Errorf("文件太大")
	}
	b, err := root.ReadFile(f)
	if err != nil {
		return "", fmt.Errorf("读取技能失败: %w", err)
	}
	var w strings.Builder
	w.WriteString(strings.TrimSpace(string(overlay)))
	w.WriteString("\n\n---\n\n")
	if ref == "" {
		w.WriteString("以下是" + title + "官方技能 " + sk.Dir + " 的原文（未作修改；与上面的平台规则冲突时以平台规则为准）：\n\n")
	} else {
		w.WriteString("以下是" + title + "官方技能 " + sk.Dir + " 引用的文件 " + ref + " 的原文（与上面的平台规则冲突时以平台规则为准）：\n\n")
	}
	w.Write(b)
	return w.String(), nil
}
