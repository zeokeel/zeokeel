package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/goccy/go-yaml"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 随基础镜像提供的工具技能（第 20.4.4.1 节，ADR-459）：
//
//   - rootfs 构建时把工具（当前只有 OfficeCLI）同一标签的官方技能目录原样放到 /usr/share/zeokeel/skills/<工具>/skills/<目录>/，
//     平台只写 skills.yaml 与 platform-overlay.md；目录结构与连接器技能相同，复用同一套校验与读取代码。
//   - 平台进程从当前 runtime.base_image 的只读挂载点读取（<rootfs_dir>/<sha256>/usr/share/zeokeel/skills/），不进 platform.skill；
//     基础镜像只读，按目录缓存。
//   - 标识 "<工具>/<名称>"（如 officecli/word）；本次任务能执行命令时系统提示带【工具技能】，load_skill 返回"附加说明 + 官方原文"，
//     不记 used.skills、不占技能名额、不降级任务来源。员工可以逐项关掉（个人偏好 toolSkillsDisabledPref）。

const (
	toolSkillsRel = "usr/share/zeokeel/skills"
	// toolSkillsDisabledPref 是员工关掉的工具技能（个人偏好里的字符串数组，元素为 "<工具>/<名称>"）。
	toolSkillsDisabledPref = "assistant.toolSkills.disabled"
)

// ToolSkillPackage 是一个工具随基础镜像提供的技能集合。
type ToolSkillPackage struct {
	Name    string
	Title   string
	Source  string
	License string
	Dir     string
	Skills  []ConnectorSkill
}

func (p ToolSkillPackage) skill(name string) (ConnectorSkill, bool) {
	for _, sk := range p.Skills {
		if sk.Name == name {
			return sk, true
		}
	}
	return ConnectorSkill{}, false
}

// ReadSkillRef 读取技能全文（ref 为空）或官方技能目录里引用的 .md 文件，前面拼平台附加说明。
func (p ToolSkillPackage) ReadSkillRef(name, ref string) (string, ConnectorSkill, error) {
	sk, ok := p.skill(name)
	if !ok {
		return "", ConnectorSkill{}, fmt.Errorf("%s 没有这个技能", p.Title)
	}
	root, err := os.OpenRoot(p.Dir)
	if err != nil {
		return "", ConnectorSkill{}, fmt.Errorf("打开工具技能目录失败: %w", err)
	}
	defer root.Close()
	body, err := readOverlaidSkill(root, p.Title, sk, ref)
	if err != nil {
		return "", ConnectorSkill{}, err
	}
	return body, sk, nil
}

// loadToolSkillPackages 读取基础镜像根目录 base 下的全部工具技能。没有技能目录时返回空；
// 个别包不合法时跳过它并返回汇总错误（其余照常可用）。
func loadToolSkillPackages(base string) ([]ToolSkillPackage, error) {
	dir := filepath.Join(base, filepath.FromSlash(toolSkillsRel))
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取工具技能目录 %q 失败: %w", dir, err)
	}
	var out []ToolSkillPackage
	var errs []error
	for _, ent := range ents {
		if !ent.IsDir() || !connectorNameRe.MatchString(ent.Name()) {
			continue
		}
		pd := filepath.Join(dir, ent.Name())
		p, perr := inspectToolSkillPackage(ent.Name(), pd)
		if perr != nil {
			errs = append(errs, fmt.Errorf("工具技能 %s：%w", ent.Name(), perr))
			continue
		}
		if len(p.Skills) > 0 {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, errors.Join(errs...)
}

func inspectToolSkillPackage(name, dir string) (ToolSkillPackage, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ToolSkillPackage{}, err
	}
	defer root.Close()
	skills, err := inspectConnectorSkills(root)
	if err != nil {
		return ToolSkillPackage{}, err
	}
	var spec connectorSkillsSpec
	if b, rerr := root.ReadFile(connectorSkillsIndex); rerr == nil {
		_ = yaml.Unmarshal(b, &spec)
	}
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		title = name
	}
	return ToolSkillPackage{Name: name, Title: title, Source: strings.TrimSpace(spec.Source), License: strings.TrimSpace(spec.License),
		Dir: dir, Skills: skills}, nil
}

// toolSkillCache 按基础镜像目录缓存（只读镜像，内容不变）。
// bounded: 按基础镜像目录一项（部署只有一两个基础镜像目录）。
var toolSkillCache sync.Map // base 目录 → []ToolSkillPackage

// toolSkillPackages 返回当前基础镜像里的工具技能；运行时不可用时 ok=false。
func (s *Service) toolSkillPackages(ctx context.Context) ([]ToolSkillPackage, bool) {
	_, st, err := s.requireRuntimeAvailable()
	if err != nil || st.RootfsDir == "" || st.BaseImage == "" {
		return nil, false
	}
	base := filepath.Join(st.RootfsDir, st.BaseImage)
	if fi, serr := os.Stat(base); serr != nil || !fi.IsDir() {
		return nil, false
	}
	pkgs, lerr := cachedToolSkillPackages(base)
	if lerr != nil {
		s.logRuntimeWarn("部分工具技能不可用", "base", base, "err", lerr)
	}
	return pkgs, true
}

// cachedToolSkillPackages 读取 base 下的工具技能并缓存；部分包加载失败时返回其余包但不缓存，
// 下次重新读取（例如镜像目录尚未完整展开时，ADR-481）。
func cachedToolSkillPackages(base string) ([]ToolSkillPackage, error) {
	if v, ok := toolSkillCache.Load(base); ok {
		return v.([]ToolSkillPackage), nil
	}
	pkgs, err := loadToolSkillPackages(base)
	if err != nil {
		return pkgs, err
	}
	toolSkillCache.Store(base, pkgs)
	return pkgs, nil
}

func (s *Service) toolSkillPackage(ctx context.Context, tool string) (ToolSkillPackage, bool) {
	pkgs, ok := s.toolSkillPackages(ctx)
	if !ok {
		return ToolSkillPackage{}, false
	}
	for _, p := range pkgs {
		if p.Name == tool {
			return p, true
		}
	}
	return ToolSkillPackage{}, false
}

// isToolSkillKey 报告 "<工具>/<名称>[/<引用>]" 是否指向当前基础镜像里的工具（用于 load_skill 分派，优先于连接器技能）。
func (s *Service) isToolSkillKey(key string) bool {
	tool, _, _, ok := ParseConnectorSkillRef(strings.TrimSpace(key))
	if !ok {
		return false
	}
	_, found := s.toolSkillPackage(context.Background(), tool)
	return found
}

// toolSkillsDisabled 读取员工关掉的工具技能。
func (s *Service) toolSkillsDisabled(ctx context.Context, user uuid.UUID) (map[string]bool, error) {
	out := map[string]bool{}
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		prefs, err := loadPreferences(ctx, tx, user, false)
		if err != nil {
			return err
		}
		var keys []string
		if raw, ok := prefs[toolSkillsDisabledPref]; ok {
			_ = json.Unmarshal(raw, &keys)
		}
		for _, k := range keys {
			out[k] = true
		}
		return nil
	})
	return out, err
}

// agentToolSkillPrompt 生成【工具技能】小节：只有本次任务能执行命令（shell）且运行时可用时注入；员工关掉的不列出。
func (s *Service) agentToolSkillPrompt(ctx context.Context, task *Task, shell bool) string {
	if !shell || task == nil {
		return ""
	}
	pkgs, ok := s.toolSkillPackages(ctx)
	if !ok || len(pkgs) == 0 {
		return ""
	}
	disabled, err := s.toolSkillsDisabled(ctx, task.UserID)
	if err != nil {
		s.logRuntimeWarn("读取员工关掉的工具技能失败，本轮不提供工具技能", "task", task.ID.String(), "err", err)
		return ""
	}
	var items []agentIndexItem
	for _, p := range pkgs {
		for _, sk := range p.Skills {
			key := ConnectorSkillKey(p.Name, sk.Name)
			if disabled[key] {
				continue
			}
			items = append(items, agentIndexItem{Key: key, Name: sk.Title, Desc: sk.Description})
		}
	}
	return agentIndexSection("工具技能", "随助理电脑提供；处理对应文件前先 load_skill(<工具>/<名称>) 读取用法，一次只加载最匹配的一个；"+
		"如果之前加载的用法已因上下文压缩而看不到或记不清命令，先重新 load_skill 再执行，不要凭猜测反复试参数；Office 文件可先用 officecli view <文件> outline 或 officecli query <文件> ... --json 定位结构", items, 0)
}

// loadToolSkill 执行 load_skill("<工具>/<名称>[/<引用>]")。
func (s *Service) loadToolSkill(ctx context.Context, task *Task, key string, shell bool) (json.RawMessage, bool) {
	fail := func(code, msg string) (json.RawMessage, bool) {
		raw, _ := json.Marshal(map[string]any{"error": map[string]any{"code": code, "message": msg}})
		return raw, true
	}
	tool, name, ref, _ := ParseConnectorSkillRef(strings.TrimSpace(key))
	if !shell {
		return fail("skill_unavailable", "这次任务不能使用助理电脑执行命令，工具技能用不了")
	}
	p, ok := s.toolSkillPackage(ctx, tool)
	if !ok {
		return fail("skill_unavailable", "助理电脑当前不可用，工具技能用不了")
	}
	disabled, err := s.toolSkillsDisabled(ctx, task.UserID)
	if err != nil {
		return fail("internal", "暂时读不到这个技能，请稍后再试")
	}
	if disabled[ConnectorSkillKey(tool, name)] {
		return fail("skill_unavailable", "员工在「我的技能」里关掉了这个技能")
	}
	body, sk, rerr := p.ReadSkillRef(name, ref)
	if rerr != nil {
		if ref != "" {
			return fail("not_found", "这个技能里没有 "+ref+"，请按技能正文里写的相对路径读取")
		}
		return fail("not_found", "没有这个技能，请看【工具技能】小节里的名称")
	}
	raw, _ := json.Marshal(map[string]any{
		"name": ConnectorSkillKey(tool, name), "title": sk.Title, "tool": tool, "toolTitle": p.Title,
		"source": "tool", "content": body, "license": sk.License,
	})
	return raw, false
}

// toolSkillToolTitle 是 load_skill 加载工具技能时的步骤标题；不是工具技能时 ok=false。
func (s *Service) toolSkillToolTitle(call agentToolCall) (string, bool) {
	var in struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(call.Input, &in) != nil || !s.isToolSkillKey(in.Name) {
		return "", false
	}
	tool, name, ref, _ := ParseConnectorSkillRef(strings.TrimSpace(in.Name))
	p, _ := s.toolSkillPackage(context.Background(), tool)
	if sk, ok := p.skill(name); ok {
		if ref != "" {
			return "查看技能资料：" + sk.Title, true
		}
		return "使用技能：" + sk.Title, true
	}
	return "使用技能", true
}

// ---- 能力：列出 / 查看 / 开关工具技能（仅界面，任何已登录用户；开关只影响本人）----

func (s *Service) toolSkillSpecs() []contract.CapabilitySpec {
	keyProp := prop("key", `{"type":"string","minLength":3,"maxLength":80}`)
	skillItem := outSchema(`"key":{"type":"string"},"name":{"type":"string"},"title":{"type":"string"},"description":{"type":"string"},"enabled":{"type":"boolean"}`,
		"key", "name", "title", "description", "enabled")
	toolItem := outSchema(`"name":{"type":"string"},"title":{"type":"string"},"source":{"type":"string"},"license":{"type":"string"},"skills":{"type":"array","items":`+skillItem+`}`,
		"name", "title", "skills")
	list := querySpec("platform.toolskill.list", "随助理电脑提供的技能",
		"列出随助理电脑（基础镜像）提供的工具技能，以及本人是否关掉了每一项（第 20.4.4.1 节）。助理电脑不可用时 available=false、tools 为空。",
		``, outSchema(`"available":{"type":"boolean"},"tools":{"type":"array","items":`+toolItem+`}`, "available", "tools"),
		s.toolSkillList, ex("列出工具技能", `{}`, ""))
	get := querySpec("platform.toolskill.get", "查看工具技能",
		"读取一个工具技能的全文（平台附加说明 + 官方原文，只读）。助理电脑不可用时返回 unavailable。",
		keyProp, outSchema(`"key":{"type":"string"},"title":{"type":"string"},"description":{"type":"string"},"tool":{"type":"string"},"toolTitle":{"type":"string"},`+
			`"content":{"type":"string"},"source":{"type":"string"},"license":{"type":"string"}`, "key", "title", "tool", "toolTitle", "content"),
		s.toolSkillGet, ex("查看 Word 技能", `{"key":"officecli/word"}`, ""))
	get.Input = json.RawMessage(objSchema(keyProp, "key"))
	set := mutationSpec("platform.toolskill.set", "开关工具技能",
		"本人关掉或重新打开一个工具技能：关掉后助理不会看到也不能加载它。只影响本人。",
		contract.RiskLow, false, keyProp+","+prop("enabled", `{"type":"boolean"}`),
		outSchema(`"key":{"type":"string"},"enabled":{"type":"boolean"}`, "key", "enabled"), []string{"key", "enabled"}, s.toolSkillSet,
		ex("关掉 Excel 技能", `{"key":"officecli/excel","enabled":false}`, ""))
	specs := []contract.CapabilitySpec{list, get, set}
	for i := range specs {
		uiOnly(&specs[i])
	}
	return specs
}

func (s *Service) toolSkillList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := requireUser(c); err != nil {
		return nil, err
	}
	pkgs, ok := s.toolSkillPackages(ctx)
	tools := []any{}
	if !ok {
		return result(map[string]any{"available": false, "tools": tools}), nil
	}
	disabled, err := s.toolSkillsDisabled(ctx, c.Principal.UserID)
	if err != nil {
		return nil, err
	}
	for _, p := range pkgs {
		items := []any{}
		for _, sk := range p.Skills {
			key := ConnectorSkillKey(p.Name, sk.Name)
			items = append(items, map[string]any{"key": key, "name": sk.Name, "title": sk.Title, "description": sk.Description, "enabled": !disabled[key]})
		}
		tools = append(tools, map[string]any{"name": p.Name, "title": p.Title, "source": p.Source, "license": p.License, "skills": items})
	}
	return result(map[string]any{"available": true, "tools": tools}), nil
}

func (s *Service) toolSkillFor(ctx context.Context, key string) (ToolSkillPackage, ConnectorSkill, error) {
	tool, name, ok := ParseConnectorSkillKey(strings.TrimSpace(key))
	if !ok {
		return ToolSkillPackage{}, ConnectorSkill{}, notFound("技能")
	}
	if _, ok := s.toolSkillPackages(ctx); !ok {
		return ToolSkillPackage{}, ConnectorSkill{}, contract.Errorf(contract.CodeUnavailable, "助理电脑当前不可用，工具技能暂时看不到")
	}
	p, found := s.toolSkillPackage(ctx, tool)
	if !found {
		return ToolSkillPackage{}, ConnectorSkill{}, notFound("技能")
	}
	sk, found := p.skill(name)
	if !found {
		return ToolSkillPackage{}, ConnectorSkill{}, notFound("技能")
	}
	return p, sk, nil
}

func (s *Service) toolSkillGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := requireUser(c); err != nil {
		return nil, err
	}
	var in struct {
		Key string `json:"key"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	p, sk, err := s.toolSkillFor(ctx, in.Key)
	if err != nil {
		return nil, err
	}
	body, _, err := p.ReadSkillRef(sk.Name, "")
	if err != nil {
		return nil, notFound("技能")
	}
	return result(map[string]any{
		"key": ConnectorSkillKey(p.Name, sk.Name), "title": sk.Title, "description": sk.Description, "tool": p.Name, "toolTitle": p.Title,
		"content": body, "source": sk.Source, "license": sk.License,
	}), nil
}

func (s *Service) toolSkillSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := requireUser(c); err != nil {
		return nil, err
	}
	var in struct {
		Key     string `json:"key"`
		Enabled bool   `json:"enabled"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	p, sk, err := s.toolSkillFor(ctx, in.Key)
	if err != nil {
		return nil, err
	}
	key := ConnectorSkillKey(p.Name, sk.Name)
	user := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		prefs, err := loadPreferences(ctx, tx, user, true)
		if err != nil {
			return nil, err
		}
		var keys []string
		if raw, ok := prefs[toolSkillsDisabledPref]; ok {
			_ = json.Unmarshal(raw, &keys)
		}
		keys = slices.DeleteFunc(keys, func(k string) bool { return k == key })
		if !in.Enabled {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		raw, _ := json.Marshal(keys)
		prefs[toolSkillsDisabledPref] = raw
		if err := savePreferencesTx(ctx, tx, user, prefs, s.d.Now()); err != nil {
			return nil, err
		}
		val := map[string]any{"key": key, "enabled": in.Enabled}
		return &outcome{Value: val}, nil
	})
}
