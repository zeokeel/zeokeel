package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ConfirmationGetID 是在每个应用端点上也提供的平台能力（工具名 confirmation_get，规格第 10.6.3 节、第 10.10.2 节）。
const ConfirmationGetID = "platform.confirmation.get"

// AppCapabilities 是一个应用当前快照中的能力（构建应用快照时由 DSL 生成）。
type AppCapabilities struct {
	App string
	// Env（v2）是快照所属环境：EnvTest 时只注册第 6.20.3 节允许的能力（TestEnvAllowed），同一能力 ID 与正式版各有一份。
	Env        contract.Env
	SnapshotNo int64
	Specs      []contract.CapabilitySpec
	// ToolNames 是 DSL `mcp.names` 指定的工具名：能力 ID → 工具名（规格第 10.2 节）。
	ToolNames map[string]string
	// Aliases 是改名字段在别名保留期内的映射：能力 ID → {旧名: 新名}（顶层参数，规格第 10.4.3 节、第 10.5 节第 ④ 步）。
	Aliases map[string]map[string]string
}

// CapabilitySet 是一个端点（平台或某个应用）的已组装能力及工具名映射，不可变。
type CapabilitySet struct {
	app        string
	env        contract.Env
	snapshotNo int64
	caps       []*Capability // 按 ID 排序
	byID       map[string]*Capability
	toolToID   map[string]string
	idToTool   map[string]string
	aliases    map[string]map[string]string
}

// App 返回应用 key；平台集合为空。
func (s *CapabilitySet) App() string { return s.app }

// Env 返回应用集合所属环境。
func (s *CapabilitySet) Env() contract.Env { return s.env }

// SnapshotNo 返回应用快照号；平台集合为 0。
func (s *CapabilitySet) SnapshotNo() int64 { return s.snapshotNo }

// Capabilities 返回按 ID 排序的能力。
func (s *CapabilitySet) Capabilities() []*Capability { return s.caps }

// Resolve 把工具名映射为能力 ID（查映射表，不做字符串拆分）。
func (s *CapabilitySet) Resolve(tool string) (string, bool) {
	id, ok := s.toolToID[tool]
	return id, ok
}

// ToolName 返回能力的 MCP 工具名；不暴露给 MCP 的能力没有工具名。
func (s *CapabilitySet) ToolName(id string) (string, bool) {
	n, ok := s.idToTool[id]
	return n, ok
}

// testEnvExcluded 是测试环境不注册的应用能力领域（第 6.20.3 节）：只在正式版中提供。
// bounded: 只读常量表，初始化后不再写入。
var testEnvExcluded = map[string]bool{"dsl": true, "migration": true, "trash": true, "bi": true, "sql": true,
	"secret": true, "assistant": true, "testenv": true}

// TestEnvAllowed 报告应用能力 id 是否在测试环境中注册（第 6.20.3 节）。
func TestEnvAllowed(app, id string) bool {
	rest, ok := strings.CutPrefix(id, app+".")
	if !ok {
		return false
	}
	domain, _, _ := strings.Cut(rest, ".")
	return !testEnvExcluded[domain]
}

// BuildAppSet 组装一个应用（某个环境）的能力并生成工具名映射。工具名重复、超长或非法时返回错误（规格第 10.2 节）。
// 测试环境先按 TestEnvAllowed 过滤能力，被去掉的能力的 mcp.names 与别名一并去掉。
func BuildAppSet(ac AppCapabilities) (*CapabilitySet, error) {
	specs, names, aliases, err := appSetInputs(ac)
	if err != nil {
		return nil, err
	}
	set, err := buildSet(contract.ScopeApp, ac.App, ac.SnapshotNo, specs, names, aliases, Build)
	if err != nil {
		return nil, err
	}
	set.env = ac.Env
	for _, c := range set.caps {
		c.Env = ac.Env
	}
	return set, nil
}

// CheckAppSet 按 BuildAppSet 的规则检查一个应用的能力集合，不保留编译结果；单个能力的检查按定义内容缓存（Check）。
// 草稿校验第 8 步用它（ADR-511）：大应用每次保存只有改动的能力需要重新编译 schema。
func CheckAppSet(ac AppCapabilities) error {
	specs, names, aliases, err := appSetInputs(ac)
	if err != nil {
		return err
	}
	_, err = buildSet(contract.ScopeApp, ac.App, ac.SnapshotNo, specs, names, aliases, checked)
	return err
}

// appSetInputs 检查应用与环境，测试环境按 TestEnvAllowed 过滤能力、mcp.names 与别名。
func appSetInputs(ac AppCapabilities) ([]contract.CapabilitySpec, map[string]string, map[string]map[string]string, error) {
	if ac.App == "" || ac.App == "platform" || strings.Contains(ac.App, "@") {
		return nil, nil, nil, fmt.Errorf("应用 key %q 无效", ac.App)
	}
	if ac.Env != contract.EnvProd && ac.Env != contract.EnvTest {
		return nil, nil, nil, fmt.Errorf("未知的环境 %q", ac.Env)
	}
	specs, names, aliases := ac.Specs, ac.ToolNames, ac.Aliases
	if ac.Env.IsTest() {
		specs, names, aliases = nil, map[string]string{}, map[string]map[string]string{}
		for _, sp := range ac.Specs {
			if TestEnvAllowed(ac.App, sp.ID) || sp.App != ac.App {
				specs = append(specs, sp) // 不属于本应用的能力交给 buildSet 报错
			}
		}
		for id, n := range ac.ToolNames {
			if TestEnvAllowed(ac.App, id) {
				names[id] = n
			}
		}
		for id, a := range ac.Aliases {
			if TestEnvAllowed(ac.App, id) {
				aliases[id] = a
			}
		}
	}
	return specs, names, aliases, nil
}

// BuildPlatformSet 组装平台能力。
func BuildPlatformSet(specs []contract.CapabilitySpec) (*CapabilitySet, error) {
	return buildSet(contract.ScopePlatform, "", 0, specs, nil, nil, Build)
}

func buildSet(scope contract.Scope, app string, no int64, specs []contract.CapabilitySpec,
	names map[string]string, aliases map[string]map[string]string, build func(contract.CapabilitySpec) (*Capability, error)) (*CapabilitySet, error) {
	set := &CapabilitySet{
		app: app, snapshotNo: no,
		byID: map[string]*Capability{}, toolToID: map[string]string{}, idToTool: map[string]string{},
		aliases: aliases,
	}
	var errs []error
	for _, sp := range specs {
		if sp.Scope != scope || sp.App != app {
			errs = append(errs, fmt.Errorf("能力 %s 不属于 %s", sp.ID, endpointName(app)))
			continue
		}
		c, err := build(sp)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if _, dup := set.byID[c.ID]; dup {
			errs = append(errs, fmt.Errorf("能力 ID %s 重复", c.ID))
			continue
		}
		set.byID[c.ID] = c
		set.caps = append(set.caps, c)
	}
	for id := range names {
		if _, ok := set.byID[id]; !ok {
			errs = append(errs, fmt.Errorf("mcp.names 引用了不存在的能力 %s", id))
		}
	}
	for id := range aliases {
		if _, ok := set.byID[id]; !ok {
			errs = append(errs, fmt.Errorf("别名引用了不存在的能力 %s", id))
		}
	}
	sort.Slice(set.caps, func(i, j int) bool { return set.caps[i].ID < set.caps[j].ID })
	for _, c := range set.caps {
		if !c.Expose.MCP {
			continue
		}
		name, ok := names[c.ID]
		if !ok {
			name = DefaultToolName(scope, app, c.ID)
		}
		if err := set.addTool(name, c.ID); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("%s 的能力无效: %w", endpointName(app), errors.Join(errs...))
	}
	return set, nil
}

func (s *CapabilitySet) addTool(name, id string) error {
	if !ValidToolName(name) {
		return fmt.Errorf("能力 %s 的工具名 %q 非法（[a-z0-9_]，≤ %d 字符），请在 mcp.names 中指定", id, name, MaxToolNameLen)
	}
	if other, dup := s.toolToID[name]; dup {
		return fmt.Errorf("工具名 %q 重复（%s、%s），请在 mcp.names 中指定", name, other, id)
	}
	s.toolToID[name] = id
	s.idToTool[id] = name
	return nil
}

// ref 返回集合的应用引用（"<key>" 或 "<key>@test"）。
func (s *CapabilitySet) ref() string {
	if s.env.IsTest() {
		return s.app + "@test"
	}
	return s.app
}

func endpointName(app string) string {
	if app == "" {
		return "平台"
	}
	return "应用 " + app
}

// Snapshot 是注册表快照 = 平台能力 + 每个 (应用, env) 当前快照中的能力（规格第 10.3 节、第 3.9 节），不可变。
// 应用集合以应用引用为键：正式版 "<key>"，测试环境 "<key>@test"；同一能力 ID 在两个环境中各有一份。
type Snapshot struct {
	platform *CapabilitySet
	apps     map[string]*CapabilitySet // 应用引用 → 集合（含 confirmation_get）
	src      map[string]*CapabilitySet // 调用方传入的原始应用集合（未加 confirmation_get），用于重建快照
	byID     map[string]*Capability    // 平台 + 正式版应用能力
	testByID map[string]*Capability    // 测试环境的应用能力
}

// NewSnapshot 由平台集合与各应用集合组成注册表快照。应用端点额外提供 confirmation_get。
func NewSnapshot(platform *CapabilitySet, apps ...*CapabilitySet) (*Snapshot, error) {
	if platform == nil {
		platform = &CapabilitySet{byID: map[string]*Capability{}, toolToID: map[string]string{}, idToTool: map[string]string{}}
	}
	snap := &Snapshot{platform: platform, apps: map[string]*CapabilitySet{}, src: map[string]*CapabilitySet{},
		byID: map[string]*Capability{}, testByID: map[string]*Capability{}}
	for id, c := range platform.byID {
		snap.byID[id] = c
	}
	confirmGet, hasConfirmGet := platform.byID[ConfirmationGetID]
	for _, a := range apps {
		ref := a.ref()
		if _, dup := snap.apps[ref]; dup {
			return nil, fmt.Errorf("应用 %s 重复", ref)
		}
		snap.src[ref] = a
		if hasConfirmGet && confirmGet.Expose.MCP {
			// 复制映射表，不修改调用方的集合。
			cp := *a
			cp.toolToID, cp.idToTool = cloneMap(a.toolToID), cloneMap(a.idToTool)
			name, _ := platform.ToolName(ConfirmationGetID)
			if err := cp.addTool(name, ConfirmationGetID); err != nil {
				return nil, fmt.Errorf("应用 %s: %w", ref, err)
			}
			a = &cp
		}
		snap.apps[ref] = a
		idx := snap.byID
		if a.env.IsTest() {
			idx = snap.testByID
		}
		for id, c := range a.byID {
			idx[id] = c
		}
	}
	return snap, nil
}

func cloneMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

// set 返回端点的集合：app 为空表示平台，否则为应用引用（"<key>" 或 "<key>@test"）。
func (s *Snapshot) set(app string) (*CapabilitySet, bool) {
	if app == "" {
		return s.platform, true
	}
	a, ok := s.apps[app]
	return a, ok
}

// Capability 按 ID 查找平台或正式版应用的能力。
func (s *Snapshot) Capability(id string) (*Capability, bool) {
	c, ok := s.byID[id]
	return c, ok
}

// CapabilityIn 按 (env, ID) 查找能力（第 3.9 节）：应用能力在 env 对应的分区中查找；平台能力不受 env 影响。
func (s *Snapshot) CapabilityIn(env contract.Env, id string) (*Capability, bool) {
	if !env.IsTest() {
		return s.Capability(id)
	}
	if c, ok := s.testByID[id]; ok {
		return c, true
	}
	c, ok := s.platform.byID[id]
	return c, ok
}

// Resolve 把端点（app 为空表示平台端点，否则为应用引用）上的工具名映射为能力 ID。
func (s *Snapshot) Resolve(app, tool string) (string, bool) {
	set, ok := s.set(app)
	if !ok {
		return "", false
	}
	return set.Resolve(tool)
}

// ToolName 返回能力在端点（app 为空表示平台端点）上的工具名。
func (s *Snapshot) ToolName(app, id string) (string, bool) {
	set, ok := s.set(app)
	if !ok {
		return "", false
	}
	return set.ToolName(id)
}

// Capabilities 返回端点（app 为空表示平台）自身的能力，按 ID 排序；未知应用返回 nil。
func (s *Snapshot) Capabilities(app string) []*Capability {
	set, ok := s.set(app)
	if !ok {
		return nil
	}
	return set.caps
}

// All 返回平台与正式版的全部能力：平台能力在前，然后按应用 key 排序（不含测试环境）。
func (s *Snapshot) All() []*Capability {
	out := append([]*Capability(nil), s.platform.caps...)
	for _, app := range s.Apps() {
		out = append(out, s.apps[app].caps...)
	}
	return out
}

// Apps 返回快照中正式版的应用 key（排序）。
func (s *Snapshot) Apps() []string {
	return s.keys(false)
}

// TestApps 返回快照中有测试环境能力的应用 key（排序）。
func (s *Snapshot) TestApps() []string {
	return s.keys(true)
}

func (s *Snapshot) keys(test bool) []string {
	out := make([]string, 0, len(s.apps))
	for _, a := range s.apps {
		if a.env.IsTest() == test {
			out = append(out, a.app)
		}
	}
	sort.Strings(out)
	return out
}

// AppSnapshotNo 返回正式版应用的快照号。
func (s *Snapshot) AppSnapshotNo(app string) (int64, bool) {
	return s.AppSnapshotNoIn(app, contract.EnvProd)
}

// AppSnapshotNoIn 返回应用在环境 env 中的快照号。
func (s *Snapshot) AppSnapshotNoIn(app string, env contract.Env) (int64, bool) {
	a, ok := s.apps[appRef(app, env)]
	if !ok {
		return 0, false
	}
	return a.snapshotNo, true
}

func appRef(app string, env contract.Env) string {
	if env.IsTest() && app != "" {
		return app + "@test"
	}
	return app
}

// aliasesFor 返回能力的别名映射。
func (s *Snapshot) aliasesFor(c *Capability) map[string]string {
	if c.App == "" {
		return nil
	}
	if a, ok := s.apps[appRef(c.App, c.Env)]; ok {
		return a.aliases[c.ID]
	}
	return nil
}

// withApp 返回替换（set 非 nil）或删除（set 为 nil）一个应用环境（app 为应用引用）后的新快照。
func (s *Snapshot) withApp(app string, set *CapabilitySet) (*Snapshot, error) {
	var apps []*CapabilitySet
	for k, a := range s.src {
		if k != app {
			apps = append(apps, a)
		}
	}
	if set != nil {
		apps = append(apps, set)
	}
	return NewSnapshot(s.platform, apps...)
}

// ValidateArgs 按调用管道第 ④ 步校验参数而不执行（含别名映射，ADR-505）：测试版拦截跨应用与平台 mutation 前
// 用它保证参数与正式版执行时一样合法。能力不存在时返回 not_found，参数不合法时返回带 FieldErrors 的 invalid_input。
func (s *Snapshot) ValidateArgs(id string, raw json.RawMessage) error {
	c, ok := s.Capability(id)
	if !ok {
		return contract.Errorf(contract.CodeNotFound, "能力 %s 不存在", id)
	}
	if _, err := prepareArgs(c, s.aliasesFor(c), raw); err != nil {
		return err
	}
	return nil
}
