package platform

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/goccy/go-yaml"

	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 连接器包（第 23.5.1.1 节，ADR-382）：connector.yaml 的解析与校验、离线导入（zeokeel connector import）与清点。
// 目录布局：<dir>/<名称>/<版本>/、<dir>/<名称>/current（当前版本号）、<dir>/.imports/<名称>@<版本>.json（导入记录）。

// ErrConnectorPackageInvalid 表示连接器包内容不合法（整包拒绝，不改动现有目录）。
var ErrConnectorPackageInvalid = errors.New("连接器包不合法")

// ConnectorSandboxRoot 是沙箱内连接器目录的挂载根（ADR-385）。
const ConnectorSandboxRoot = "/opt/zeokeel/connectors"

const (
	connectorManifestFile = "connector.yaml"
	connectorCurrentFile  = "current"
	connectorImportsDir   = ".imports"
	connectorIconMax      = 32 << 10
	connectorDescMax      = 200
)

// 连接方式（identity.modes）。
const (
	ConnectorModeOrg      = "org"
	ConnectorModePersonal = "personal"
)

// 能做的事 / 命令的分类（第 23.5.3 节）。
const (
	ConnectorKindRead      = "read"
	ConnectorKindSelfWrite = "self_write"
	ConnectorKindOutbound  = "outbound"
	ConnectorKindBlocked   = "blocked"
)

// 连接器可要求的企业应用（ADR-381）。
var connectorEnterpriseApps = []string{"wecom", "dingtalk", "feishu", "wecom_bot", "wechat_mp"}

var (
	connectorNameRe    = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
	connectorVersionRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,63}$`)
	connectorEnvRe     = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	connectorBinRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	connectorHostRe    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)
	connectorArches    = []string{"linux-amd64", "linux-arm64"}
)

// ConnectorAbility 是"能做的事"的一项。
type ConnectorAbility struct {
	Name string `yaml:"name" json:"name"`
	Kind string `yaml:"kind" json:"kind"`
}

// ConnectorIdentity 是连接方式声明。
type ConnectorIdentity struct {
	Modes   []string `yaml:"modes" json:"modes"`
	Default string   `yaml:"default" json:"default"`
}

// ConnectorManifest 是 connector.yaml。
type ConnectorManifest struct {
	Name          string             `yaml:"name" json:"name"`
	Title         string             `yaml:"title" json:"title"`
	Version       string             `yaml:"version" json:"version"`
	License       string             `yaml:"license" json:"license"`
	Vendor        string             `yaml:"vendor" json:"vendor,omitempty"`
	Description   string             `yaml:"description" json:"description,omitempty"`
	Identity      ConnectorIdentity  `yaml:"identity" json:"identity"`
	EnterpriseApp string             `yaml:"enterprise_app" json:"enterpriseApp,omitempty"`
	Env           []string           `yaml:"env" json:"env,omitempty"`
	Domains       []string           `yaml:"domains" json:"domains,omitempty"`
	Bin           string             `yaml:"bin" json:"bin"`
	Abilities     []ConnectorAbility `yaml:"abilities" json:"abilities,omitempty"`
	Guide         string             `yaml:"guide" json:"guide"`
	Commands      string             `yaml:"commands" json:"commands"`
	Icon          string             `yaml:"icon" json:"icon"`
}

// SupportsOrg 报告是否支持企业凭据（方式 A）。
func (m *ConnectorManifest) SupportsOrg() bool {
	return slices.Contains(m.Identity.Modes, ConnectorModeOrg)
}

// SupportsPersonal 报告是否支持员工个人授权（方式 B）。
func (m *ConnectorManifest) SupportsPersonal() bool {
	return slices.Contains(m.Identity.Modes, ConnectorModePersonal)
}

// ParseConnectorManifest 严格解析并校验 connector.yaml（未声明的字段报错），补缺省值。
func ParseConnectorManifest(b []byte) (*ConnectorManifest, error) {
	var m ConnectorManifest
	if err := yaml.UnmarshalWithOptions(b, &m, yaml.Strict()); err != nil {
		return nil, fmt.Errorf("connector.yaml 格式错误: %s", yaml.FormatError(err, false, false))
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func (m *ConnectorManifest) validate() error {
	var probs []string
	add := func(f string, a ...any) { probs = append(probs, fmt.Sprintf(f, a...)) }
	if !connectorNameRe.MatchString(m.Name) {
		add("name 必须是 2～32 位小写字母、数字或连字符且以字母开头，当前为 %q", m.Name)
	}
	if strings.TrimSpace(m.Title) == "" {
		add("title 必填")
	}
	if !connectorVersionRe.MatchString(m.Version) {
		add("version 必填，只能含字母、数字和 . + _ -，当前为 %q", m.Version)
	}
	if strings.TrimSpace(m.License) == "" {
		add("license 必填（第三方许可证，如 MIT）")
	}
	if utf8.RuneCountInString(m.Description) > connectorDescMax {
		add("description 不能超过 %d 字", connectorDescMax)
	}
	if len(m.Identity.Modes) == 0 {
		add("identity.modes 必填（org、personal 之一或两者）")
	}
	for i, md := range m.Identity.Modes {
		if md != ConnectorModeOrg && md != ConnectorModePersonal {
			add("identity.modes 只能是 org 或 personal，不能是 %q", md)
		} else if slices.Contains(m.Identity.Modes[:i], md) {
			add("identity.modes 重复：%q", md)
		}
	}
	if m.Identity.Default == "" && len(m.Identity.Modes) > 0 {
		m.Identity.Default = m.Identity.Modes[0]
	} else if m.Identity.Default != "" && !slices.Contains(m.Identity.Modes, m.Identity.Default) {
		add("identity.default 必须是 identity.modes 之一，当前为 %q", m.Identity.Default)
	}
	if m.EnterpriseApp != "" && !slices.Contains(connectorEnterpriseApps, m.EnterpriseApp) {
		add("enterprise_app 只能是 %s，当前为 %q", strings.Join(connectorEnterpriseApps, "、"), m.EnterpriseApp)
	}
	for _, e := range m.Env {
		if !connectorEnvRe.MatchString(e) {
			add("env 中的变量名必须是大写字母、数字和下划线，当前为 %q", e)
		}
	}
	for _, d := range m.Domains {
		if !connectorHostRe.MatchString(d) {
			add("domains 只能填主机名（如 open.feishu.cn），当前为 %q", d)
		}
	}
	if m.Bin == "" || !connectorBinRe.MatchString(m.Bin) {
		add("bin 必填，只能是程序文件名（不含路径），当前为 %q", m.Bin)
	}
	for _, a := range m.Abilities {
		if strings.TrimSpace(a.Name) == "" {
			add("abilities 的 name 必填")
		}
		if a.Kind != ConnectorKindRead && a.Kind != ConnectorKindSelfWrite && a.Kind != ConnectorKindOutbound {
			add("abilities 的 kind 只能是 read、self_write 或 outbound，当前为 %q", a.Kind)
		}
	}
	for _, f := range []struct {
		key string
		v   *string
		def string
	}{{"guide", &m.Guide, "guide.md"}, {"commands", &m.Commands, "commands.yaml"}, {"icon", &m.Icon, "icon.svg"}} {
		if *f.v == "" {
			*f.v = f.def
		} else if !connectorBinRe.MatchString(*f.v) {
			add("%s 只能是包内的文件名，当前为 %q", f.key, *f.v)
		}
	}
	if len(probs) > 0 {
		return fmt.Errorf("connector.yaml 校验失败：%s", strings.Join(probs, "；"))
	}
	return nil
}

// ConnectorCommandRule 是 commands.yaml 的一条（第 23.5.3 节）；其余字段由 connector_run / connector_send 使用。
type ConnectorCommandRule struct {
	Match []string       `json:"match"`
	Kind  string         `json:"kind"`
	Extra map[string]any `json:"extra,omitempty"`
}

// ParseConnectorCommands 解析 commands.yaml：[{match: [...], kind: read|self_write|outbound|blocked, ...}]。
func ParseConnectorCommands(b []byte) ([]ConnectorCommandRule, error) {
	var raw []map[string]any
	if err := yaml.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("commands.yaml 格式错误: %s", yaml.FormatError(err, false, false))
	}
	out := make([]ConnectorCommandRule, 0, len(raw))
	for i, r := range raw {
		var rule ConnectorCommandRule
		ms, ok := r["match"].([]any)
		if !ok || len(ms) == 0 {
			return nil, fmt.Errorf("commands.yaml 第 %d 条缺少 match（命令前缀列表）", i+1)
		}
		for _, x := range ms {
			s, ok := x.(string)
			if !ok || s == "" {
				return nil, fmt.Errorf("commands.yaml 第 %d 条的 match 只能是非空字符串", i+1)
			}
			rule.Match = append(rule.Match, s)
		}
		rule.Kind, _ = r["kind"].(string)
		switch rule.Kind {
		case ConnectorKindRead, ConnectorKindSelfWrite, ConnectorKindOutbound, ConnectorKindBlocked:
		default:
			return nil, fmt.Errorf("commands.yaml 第 %d 条的 kind 只能是 read、self_write、outbound 或 blocked，当前为 %v", i+1, r["kind"])
		}
		for k, v := range r {
			if k == "match" || k == "kind" {
				continue
			}
			if rule.Extra == nil {
				rule.Extra = map[string]any{}
			}
			rule.Extra[k] = v
		}
		out = append(out, rule)
	}
	return out, nil
}

// ConnectorPackage 是一个已导入（磁盘上）的连接器版本。
type ConnectorPackage struct {
	Manifest   *ConnectorManifest     `json:"manifest"`
	Dir        string                 `json:"-"`
	Current    bool                   `json:"current"`
	SHA256     string                 `json:"sha256,omitempty"`
	Source     string                 `json:"source,omitempty"`
	ImportedAt time.Time              `json:"importedAt,omitzero"`
	Problems   []string               `json:"problems,omitempty"`
	IconData   string                 `json:"-"`
	Commands   []ConnectorCommandRule `json:"-"`
	// Skills 是包内 skills/ 下的技能（不含由 guide.md 生成的总览；ADR-419），完整列表用 SkillIndex。
	Skills []ConnectorSkill `json:"-"`
}

// connectorImportRecord 是 .imports/<名称>@<版本>.json。
type connectorImportRecord struct {
	Name       string    `json:"name"`
	Version    string    `json:"version"`
	SHA256     string    `json:"sha256"`
	Source     string    `json:"source"`
	ImportedAt time.Time `json:"importedAt"`
}

// ConnectorSandboxDir 返回连接器在沙箱内的目录。
func ConnectorSandboxDir(name string) string { return path.Join(ConnectorSandboxRoot, name) }

// ConnectorSandboxBin 返回连接器程序在沙箱内的路径（本机架构）。
func ConnectorSandboxBin(m *ConnectorManifest) string {
	return path.Join(ConnectorSandboxRoot, m.Name, "bin", "linux-"+runtime.GOARCH, m.Bin)
}

// inspectConnectorDir 读取并校验一个连接器目录；返回的 error 表示不合法（导入时整包拒绝）。
func inspectConnectorDir(dir string) (*ConnectorPackage, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("打开连接器目录失败: %w", err)
	}
	defer root.Close()
	b, err := root.ReadFile(connectorManifestFile)
	if err != nil {
		return nil, fmt.Errorf("缺少 connector.yaml")
	}
	m, err := ParseConnectorManifest(b)
	if err != nil {
		return nil, err
	}
	p := &ConnectorPackage{Manifest: m, Dir: dir}
	var arches []string
	for _, a := range connectorArches {
		if fi, err := root.Stat(path.Join("bin", a, m.Bin)); err == nil && fi.Mode().IsRegular() {
			arches = append(arches, a)
		}
	}
	if len(arches) == 0 {
		return nil, fmt.Errorf("缺少程序文件：bin/linux-amd64/%s 或 bin/linux-arm64/%s 至少要有一个", m.Bin, m.Bin)
	}
	host := "linux-" + runtime.GOARCH
	if !slices.Contains(arches, host) {
		p.Problems = append(p.Problems, fmt.Sprintf("缺少本机架构（%s）的程序，这台服务器上用不了", host))
	} else if fi, _ := root.Stat(path.Join("bin", host, m.Bin)); fi != nil && fi.Mode().Perm()&0o111 == 0 {
		p.Problems = append(p.Problems, fmt.Sprintf("程序 bin/%s/%s 没有可执行权限", host, m.Bin))
	}
	if cb, err := root.ReadFile(m.Commands); err == nil {
		rules, err := ParseConnectorCommands(cb)
		if err != nil {
			return nil, err
		}
		p.Commands = rules
	}
	skills, err := inspectConnectorSkills(root)
	if err != nil {
		return nil, err
	}
	p.Skills = skills
	if ib, err := root.ReadFile(m.Icon); err == nil {
		if len(ib) > connectorIconMax {
			return nil, fmt.Errorf("%s 不能超过 32 KB", m.Icon)
		}
		if strings.HasSuffix(strings.ToLower(m.Icon), ".svg") {
			p.IconData = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(ib)
		}
	}
	return p, nil
}

// ConnectorImportOptions 是一次导入的参数。
type ConnectorImportOptions struct {
	Dir     string           // connectors.dir（绝对路径）
	TarPath string           // zeokeel-connectors-<日期>.tar（或 .tar.gz）
	Now     func() time.Time // 测试注入
	// KeepNewer：已有更新的当前版本时不切换（镜像内置包不覆盖管理员另行导入的新版本，ADR-492）。
	KeepNewer bool
	// RefreshSameSource：同版本目录若由同名包文件导入、内容不同（sha256 变了），换成新内容
	//（镜像内置包升级时 CLI 版本不变但平台侧文件变了，ADR-495）。
	RefreshSameSource bool
}

// ConnectorImported 是导入结果中的一个连接器。
type ConnectorImported struct {
	Name            string
	Title           string
	Version         string
	AlreadyImported bool
	Problems        []string
}

// ConnectorImportResult 是一次导入的结果。
type ConnectorImportResult struct {
	SHA256 string
	Items  []ConnectorImported
}

// ImportConnectors 离线导入连接器发布物：安全解压到临时目录、逐个校验（任一不合法整包拒绝），
// 再把每个连接器移到 <dir>/<名称>/<版本>/ 并切换当前版本。已存在的版本不重复解压。
func ImportConnectors(ctx context.Context, opts ConnectorImportOptions) (ConnectorImportResult, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	if opts.Dir == "" || !filepath.IsAbs(opts.Dir) {
		return ConnectorImportResult{}, fmt.Errorf("连接器目录必须为绝对路径：%q", opts.Dir)
	}
	sum, _, err := sandbox.FileSHA256(ctx, opts.TarPath)
	if err != nil {
		return ConnectorImportResult{}, err
	}
	if err := ensureDir0755(opts.Dir); err != nil {
		return ConnectorImportResult{}, err
	}
	tmp, err := os.MkdirTemp(opts.Dir, ".import-")
	if err != nil {
		return ConnectorImportResult{}, fmt.Errorf("创建导入临时目录失败: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if _, _, err := sandbox.ExtractTarSafe(ctx, opts.TarPath, tmp); err != nil {
		if errors.Is(err, sandbox.ErrRootfsInvalid) {
			return ConnectorImportResult{}, fmt.Errorf("%w：%v", ErrConnectorPackageInvalid, err)
		}
		return ConnectorImportResult{}, err
	}
	entries, err := os.ReadDir(tmp)
	if err != nil {
		return ConnectorImportResult{}, fmt.Errorf("读取导入临时目录失败: %w", err)
	}
	var pkgs []*ConnectorPackage
	var probs []string
	for _, e := range entries {
		if !e.IsDir() {
			probs = append(probs, fmt.Sprintf("%s：包的根目录下只能是连接器目录", e.Name()))
			continue
		}
		p, err := inspectConnectorDir(filepath.Join(tmp, e.Name()))
		if err != nil {
			probs = append(probs, fmt.Sprintf("%s：%v", e.Name(), err))
			continue
		}
		if p.Manifest.Name != e.Name() {
			probs = append(probs, fmt.Sprintf("%s：目录名必须与 connector.yaml 的 name（%s）一致", e.Name(), p.Manifest.Name))
			continue
		}
		pkgs = append(pkgs, p)
	}
	if len(probs) > 0 {
		return ConnectorImportResult{}, fmt.Errorf("%w（未改动现有连接器）：%s", ErrConnectorPackageInvalid, strings.Join(probs, "；"))
	}
	if len(pkgs) == 0 {
		return ConnectorImportResult{}, fmt.Errorf("%w：包里没有连接器（根目录下应是一个个连接器目录）", ErrConnectorPackageInvalid)
	}
	res := ConnectorImportResult{SHA256: sum}
	for _, p := range pkgs {
		m := p.Manifest
		item := ConnectorImported{Name: m.Name, Title: m.Title, Version: m.Version, Problems: p.Problems}
		nameDir := filepath.Join(opts.Dir, m.Name)
		final := filepath.Join(nameDir, m.Version)
		exists := false
		if fi, err := os.Lstat(final); err == nil && fi.IsDir() {
			exists = true
			if opts.RefreshSameSource {
				if rec, ok := readConnectorRecord(opts.Dir, m.Name, m.Version); ok && rec.Source == filepath.Base(opts.TarPath) && rec.SHA256 != sum {
					// 旧内容移进临时目录，随导入结束一起清理
					if err := os.Rename(final, filepath.Join(tmp, ".old-"+m.Name)); err != nil {
						return res, fmt.Errorf("替换连接器 %s %s 失败: %w", m.Name, m.Version, err)
					}
					exists = false
				}
			}
		}
		if exists {
			item.AlreadyImported = true
		} else {
			if err := ensureDir0755(nameDir); err != nil {
				return res, err
			}
			if err := os.Chmod(p.Dir, 0o755); err != nil {
				return res, fmt.Errorf("设置连接器目录权限失败: %w", err)
			}
			if err := writeConnectorRecord(opts.Dir, connectorImportRecord{
				Name: m.Name, Version: m.Version, SHA256: sum, Source: filepath.Base(opts.TarPath), ImportedAt: now().UTC(),
			}); err != nil {
				return res, err
			}
			if err := os.Rename(p.Dir, final); err != nil {
				return res, fmt.Errorf("启用连接器 %s %s 失败: %w", m.Name, m.Version, err)
			}
		}
		if cur := readConnectorCurrent(nameDir); opts.KeepNewer && cur != "" && compareConnectorVersions(cur, m.Version) >= 0 {
			res.Items = append(res.Items, item)
			continue
		}
		if err := writeFileAtomic(filepath.Join(nameDir, connectorCurrentFile), []byte(m.Version+"\n")); err != nil {
			return res, fmt.Errorf("切换 %s 的当前版本失败: %w", m.Name, err)
		}
		res.Items = append(res.Items, item)
	}
	sort.Slice(res.Items, func(i, j int) bool { return res.Items[i].Name < res.Items[j].Name })
	return res, nil
}

// ListConnectors 列出目录下全部连接器的全部版本：按名称排序，同名的当前版本在前、其余按导入时间倒序。目录不存在时返回空。
// 单个版本损坏时不报错，而是作为带问题的条目返回（manifest 为空的跳过）。
func ListConnectors(dir string) ([]ConnectorPackage, error) {
	names, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取连接器目录 %q 失败: %w", dir, err)
	}
	var out []ConnectorPackage
	for _, n := range names {
		if !n.IsDir() || !connectorNameRe.MatchString(n.Name()) {
			continue
		}
		nameDir := filepath.Join(dir, n.Name())
		cur := readConnectorCurrent(nameDir)
		vers, err := os.ReadDir(nameDir)
		if err != nil {
			return nil, fmt.Errorf("读取连接器 %s 失败: %w", n.Name(), err)
		}
		for _, v := range vers {
			if !v.IsDir() || !connectorVersionRe.MatchString(v.Name()) {
				continue
			}
			p, err := inspectConnectorDir(filepath.Join(nameDir, v.Name()))
			if err != nil || p.Manifest.Name != n.Name() || p.Manifest.Version != v.Name() {
				continue // 手工放入的损坏目录：doctor 另行报告
			}
			p.Current = v.Name() == cur
			if b, err := os.ReadFile(filepath.Join(dir, connectorImportsDir, n.Name()+"@"+v.Name()+".json")); err == nil {
				var rec connectorImportRecord
				if json.Unmarshal(b, &rec) == nil {
					p.SHA256, p.Source, p.ImportedAt = rec.SHA256, rec.Source, rec.ImportedAt
				}
			}
			out = append(out, *p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Manifest.Name != b.Manifest.Name {
			return a.Manifest.Name < b.Manifest.Name
		}
		if a.Current != b.Current {
			return a.Current
		}
		if !a.ImportedAt.Equal(b.ImportedAt) {
			return a.ImportedAt.After(b.ImportedAt)
		}
		return a.Manifest.Version > b.Manifest.Version
	})
	return out, nil
}

// CurrentConnectors 返回每个连接器的当前版本（名称 → 包）。
func CurrentConnectors(dir string) (map[string]ConnectorPackage, error) {
	all, err := ListConnectors(dir)
	if err != nil {
		return nil, err
	}
	out := map[string]ConnectorPackage{}
	for _, p := range all {
		if p.Current {
			out[p.Manifest.Name] = p
		}
	}
	return out, nil
}

func readConnectorCurrent(nameDir string) string {
	b, err := os.ReadFile(filepath.Join(nameDir, connectorCurrentFile))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func ensureDir0755(dir string) error {
	if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建目录 %q 失败: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return fmt.Errorf("设置目录 %q 权限失败: %w", dir, err)
	}
	return nil
}

func writeFileAtomic(p string, b []byte) error {
	if err := os.WriteFile(p+".tmp", b, 0o644); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

func readConnectorRecord(dir, name, version string) (connectorImportRecord, bool) {
	var rec connectorImportRecord
	b, err := os.ReadFile(filepath.Join(dir, connectorImportsDir, name+"@"+version+".json"))
	if err != nil || json.Unmarshal(b, &rec) != nil {
		return rec, false
	}
	return rec, true
}

func writeConnectorRecord(dir string, rec connectorImportRecord) error {
	d := filepath.Join(dir, connectorImportsDir)
	if err := ensureDir0755(d); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("编码导入记录失败: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(d, rec.Name+"@"+rec.Version+".json"), append(b, '\n')); err != nil {
		return fmt.Errorf("写导入记录失败: %w", err)
	}
	return nil
}

// CheckConnectorsDir 供 doctor 使用：返回各连接器的当前版本，以及没有可用当前版本的连接器（业务化说明）。目录不存在时返回空。
func CheckConnectorsDir(dir string) ([]ConnectorPackage, []string, error) {
	names, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("读取连接器目录 %q 失败: %w", dir, err)
	}
	cur, err := CurrentConnectors(dir)
	if err != nil {
		return nil, nil, err
	}
	var pkgs []ConnectorPackage
	var issues []string
	for _, n := range names {
		if !n.IsDir() || !connectorNameRe.MatchString(n.Name()) {
			continue
		}
		p, ok := cur[n.Name()]
		if !ok {
			v := readConnectorCurrent(filepath.Join(dir, n.Name()))
			issues = append(issues, fmt.Sprintf("%s 没有可用的当前版本（current=%q），请重新导入", n.Name(), v))
			continue
		}
		for _, pr := range p.Problems {
			issues = append(issues, n.Name()+"："+pr)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, issues, nil
}
