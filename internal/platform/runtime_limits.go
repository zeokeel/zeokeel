package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 沙箱资源限额（第 20.2.7 节，ADR-462）：
//   - 全局默认存 platform.setting 的 runtime.limits.default（{cpuMillis, memoryMB, workspaceMB, sessionScratchMB}）；
//   - 员工单独设置存 platform.user_runtime_limit（每列可空，空 = 沿用全局默认；三列都空时删除该行）；
//   - 生效值 = 员工单独设置 ?? 全局默认 ?? 代码默认，每次执行前计算；
//   - 只有 platform_admin 可以读写；不支持按部门设置，org_admin 不能调整。

// SettingRuntimeLimitsDefault 是全局默认限额的设置键（只能经 platform.runtime.limits.default.set 修改）。
const SettingRuntimeLimitsDefault = "runtime.limits.default"

// 限额范围（第 20.2.7 节表格）。CPU / 内存的上限另按本机容量校验。
const (
	runtimeLimitCPUMin       = 250
	runtimeLimitMemoryMin    = 256
	runtimeLimitWorkspaceMin = 256
	runtimeLimitWorkspaceMax = 1048576
	runtimeLimitScratchMin   = 256
	runtimeLimitScratchMax   = 65536
)

// RuntimeCapacity 是本机可分给单次执行的 CPU（毫核）与内存（MB）上限。
type RuntimeCapacity = sandbox.Capacity

// runtimeLimitDefaults 是全局默认限额（JSON 即设置值）。
type runtimeLimitDefaults struct {
	CPUMillis        int `json:"cpuMillis"`
	MemoryMB         int `json:"memoryMB"`
	WorkspaceMB      int `json:"workspaceMB"`
	SessionScratchMB int `json:"sessionScratchMB"`
}

func codeRuntimeLimitDefaults() runtimeLimitDefaults {
	d := sandbox.DefaultLimits()
	return runtimeLimitDefaults{CPUMillis: d.CPUMillis, MemoryMB: d.MemoryMB, WorkspaceMB: d.DiskMB, SessionScratchMB: d.ScratchMB}
}

// runtimeLimitOverride 是员工单独设置；nil 表示沿用全局默认。
type runtimeLimitOverride struct {
	CPUMillis   *int
	MemoryMB    *int
	WorkspaceMB *int
}

func (o runtimeLimitOverride) empty() bool {
	return o.CPUMillis == nil && o.MemoryMB == nil && o.WorkspaceMB == nil
}

func (o runtimeLimitOverride) out() map[string]any {
	m := map[string]any{}
	if o.CPUMillis != nil {
		m["cpuMillis"] = *o.CPUMillis
	}
	if o.MemoryMB != nil {
		m["memoryMB"] = *o.MemoryMB
	}
	if o.WorkspaceMB != nil {
		m["workspaceMB"] = *o.WorkspaceMB
	}
	return m
}

// effectiveRuntimeLimits 按「员工单独设置 ?? 全局默认」合成执行用限额（进程数沿用代码默认）。
func effectiveRuntimeLimits(d runtimeLimitDefaults, o runtimeLimitOverride) sandbox.Limits {
	l := sandbox.DefaultLimits()
	l.CPUMillis, l.MemoryMB, l.DiskMB, l.ScratchMB = d.CPUMillis, d.MemoryMB, d.WorkspaceMB, d.SessionScratchMB
	if o.CPUMillis != nil {
		l.CPUMillis = *o.CPUMillis
	}
	if o.MemoryMB != nil {
		l.MemoryMB = *o.MemoryMB
	}
	if o.WorkspaceMB != nil {
		l.DiskMB = *o.WorkspaceMB
	}
	return l
}

func limitsOut(l sandbox.Limits) map[string]any {
	return map[string]any{"cpuMillis": l.CPUMillis, "memoryMB": l.MemoryMB, "workspaceMB": l.DiskMB}
}

// loadRuntimeLimitDefaultsTx 读取全局默认；未设置或某项为 0 时用代码默认。
func loadRuntimeLimitDefaultsTx(ctx context.Context, tx pgx.Tx) (runtimeLimitDefaults, error) {
	out := codeRuntimeLimitDefaults()
	raw, err := store.GetSetting(ctx, tx, SettingRuntimeLimitsDefault)
	if errors.Is(err, store.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("读取资源限额默认值: %w", err)
	}
	var v runtimeLimitDefaults
	if err := json.Unmarshal(raw, &v); err != nil {
		return out, fmt.Errorf("解析资源限额默认值: %w", err)
	}
	pick := func(dst *int, v int) {
		if v > 0 {
			*dst = v
		}
	}
	pick(&out.CPUMillis, v.CPUMillis)
	pick(&out.MemoryMB, v.MemoryMB)
	pick(&out.WorkspaceMB, v.WorkspaceMB)
	pick(&out.SessionScratchMB, v.SessionScratchMB)
	return out, nil
}

func loadRuntimeLimitOverrideTx(ctx context.Context, tx pgx.Tx, user uuid.UUID) (runtimeLimitOverride, error) {
	var o runtimeLimitOverride
	err := tx.QueryRow(ctx, `SELECT cpu_millis, memory_mb, workspace_mb FROM platform.user_runtime_limit WHERE user_id = $1`, user).
		Scan(&o.CPUMillis, &o.MemoryMB, &o.WorkspaceMB)
	if errors.Is(err, pgx.ErrNoRows) {
		return runtimeLimitOverride{}, nil
	}
	if err != nil {
		return o, fmt.Errorf("读取员工资源限额: %w", err)
	}
	return o, nil
}

// RuntimeLimitsFor 返回员工当前生效的资源限额（每次执行前调用）。读取失败时返回代码默认与错误。
func (s *Service) RuntimeLimitsFor(ctx context.Context, user uuid.UUID) (sandbox.Limits, error) {
	var out sandbox.Limits
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		d, err := loadRuntimeLimitDefaultsTx(ctx, tx)
		if err != nil {
			return err
		}
		o, err := loadRuntimeLimitOverrideTx(ctx, tx, user)
		if err != nil {
			return err
		}
		out = effectiveRuntimeLimits(d, o)
		return nil
	})
	if err != nil {
		return sandbox.DefaultLimits(), err
	}
	return out, nil
}

func (s *Service) capacity(ctx context.Context) RuntimeCapacity {
	if s.runtimeCapacity != nil {
		return s.runtimeCapacity()
	}
	return sandbox.DetectCapacity(ctx, sandbox.DefaultCapacityCgroupDir, sandbox.DefaultMeminfoPath)
}

// checkRuntimeLimitValue 校验单项限额；返回 nil 表示合法。
func checkRuntimeLimitValue(field string, v int, capa RuntimeCapacity) error {
	in := func(lo, hi int, unit string) error {
		if v < lo || v > hi {
			return validation(field, reasonInvalid, fmt.Sprintf("%s 必须在 %d–%d %s 之间", field, lo, hi, unit))
		}
		return nil
	}
	switch field {
	case "cpuMillis":
		return in(runtimeLimitCPUMin, max(runtimeLimitCPUMin, capa.CPUMillis), "毫核（本机可用上限）")
	case "memoryMB":
		return in(runtimeLimitMemoryMin, max(runtimeLimitMemoryMin, capa.MemoryMB), "MB（本机可用上限）")
	case "workspaceMB":
		return in(runtimeLimitWorkspaceMin, runtimeLimitWorkspaceMax, "MB")
	case "sessionScratchMB":
		return in(runtimeLimitScratchMin, runtimeLimitScratchMax, "MB")
	}
	return validation(field, reasonInvalid, "未知的限额项 "+field)
}

func (s *Service) runtimeLimitsAdmin(ctx context.Context, c *contract.Call) error {
	return s.runtimeAdminOnly(ctx, c, "仅平台管理员可设置助理电脑的资源限额")
}

const runtimeLimitItemProps = `"cpuMillis":{"type":"integer"},"memoryMB":{"type":"integer"},"workspaceMB":{"type":"integer"}`

// runtimeLimitSpecs 返回 5 个资源限额能力（仅界面，platform_admin）。
func (s *Service) runtimeLimitSpecs() []contract.CapabilitySpec {
	defaultsProps := runtimeLimitItemProps + `,"sessionScratchMB":{"type":"integer"}`
	capaProps := `"cpuMillis":{"type":"integer"},"memoryMB":{"type":"integer"}`
	defOut := outSchema(defaultsProps+`,"capacity":`+outSchema(capaProps, "cpuMillis", "memoryMB"),
		"cpuMillis", "memoryMB", "workspaceMB", "sessionScratchMB", "capacity")
	defSetOut := outSchema(defaultsProps, "cpuMillis", "memoryMB", "workspaceMB", "sessionScratchMB")
	nullableInt := `{"type":["integer","null"]}`
	userIn := `"userId":` + uuidType
	userSetIn := userIn + `,"cpuMillis":` + nullableInt + `,"memoryMB":` + nullableInt + `,"workspaceMB":` + nullableInt
	userOut := outSchema(`"userId":`+uuidType+`,"override":`+outSchema(runtimeLimitItemProps)+`,"effective":`+outSchema(runtimeLimitItemProps, "cpuMillis", "memoryMB", "workspaceMB"),
		"userId", "override", "effective")

	defGet := querySpec("platform.runtime.limits.default.get", "查看资源限额默认值",
		"读取助理电脑的全局默认资源限额（CPU 毫核、内存 MB、工作区空间 MB、会话临时空间 MB）与本机可设上限 capacity（第 20.2.7 节）。仅平台管理员。",
		``, defOut, s.runtimeLimitsDefaultGet,
		ex("查看默认限额", `{}`, `{"cpuMillis":1000,"memoryMB":1024,"workspaceMB":2048,"sessionScratchMB":2048,"capacity":{"cpuMillis":4000,"memoryMB":8192}}`))
	defSet := mutationSpec("platform.runtime.limits.default.set", "设置资源限额默认值",
		"设置全员默认的资源限额：CPU 与内存下一次执行生效，工作区空间立即生效（调大在线扩容，已用超过新上限时不缩），会话临时空间对新建或重置的会话生效。"+
			"CPU 250 至本机可用、内存 256 MB 至本机可用、工作区 256–1048576 MB、会话临时空间 256–65536 MB。仅平台管理员；写审计。",
		contract.RiskMedium, false, defaultsProps, defSetOut, []string{"cpuMillis", "memoryMB", "workspaceMB", "sessionScratchMB"}, s.runtimeLimitsDefaultSet,
		ex("设置默认限额", `{"cpuMillis":1000,"memoryMB":1024,"workspaceMB":2048,"sessionScratchMB":2048}`, `{"cpuMillis":1000,"memoryMB":1024,"workspaceMB":2048,"sessionScratchMB":2048}`))
	userGet := querySpec("platform.runtime.limits.user.get", "查看员工资源限额",
		"读取某员工的单独设置（override，未设置的项不出现）与生效值（effective）。仅平台管理员；员工不存在返回 not_found。",
		userIn, userOut, s.runtimeLimitsUserGet,
		ex("查看员工限额", `{"userId":"`+exAdminUser+`"}`, ""))
	userSet := mutationSpec("platform.runtime.limits.user.set", "单独设置员工资源限额",
		"为某员工单独设置 CPU、内存、工作区空间：省略的项不改，null 恢复沿用默认；三项都沿用默认时删除单独设置。范围同默认值。仅平台管理员；写审计（旧值、新值）。",
		contract.RiskMedium, false, userSetIn, userOut, []string{"userId"}, s.runtimeLimitsUserSet,
		ex("单独设置 CPU", `{"userId":"`+exAdminUser+`","cpuMillis":2000}`, ""))
	userClear := mutationSpec("platform.runtime.limits.user.clear", "恢复员工默认资源限额",
		"删除某员工的单独设置，三项全部恢复沿用默认。仅平台管理员；写审计。",
		contract.RiskMedium, false, userIn, userOut, []string{"userId"}, s.runtimeLimitsUserClear,
		ex("恢复默认", `{"userId":"`+exAdminUser+`"}`, ""))
	specs := []contract.CapabilitySpec{defGet, defSet, userGet, userSet, userClear}
	for i := range specs {
		uiOnly(&specs[i])
	}
	return specs
}

func (s *Service) runtimeLimitsDefaultGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.runtimeLimitsAdmin(ctx, c); err != nil {
		return nil, err
	}
	var d runtimeLimitDefaults
	if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		d, err = loadRuntimeLimitDefaultsTx(ctx, tx)
		return err
	}); err != nil {
		return nil, err
	}
	capa := s.capacity(ctx)
	return result(map[string]any{"cpuMillis": d.CPUMillis, "memoryMB": d.MemoryMB, "workspaceMB": d.WorkspaceMB, "sessionScratchMB": d.SessionScratchMB,
		"capacity": map[string]any{"cpuMillis": capa.CPUMillis, "memoryMB": capa.MemoryMB}}), nil
}

func (s *Service) runtimeLimitsDefaultSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.runtimeLimitsAdmin(ctx, c); err != nil {
		return nil, err
	}
	var in runtimeLimitDefaults
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	capa := s.capacity(ctx)
	for _, f := range []struct {
		name string
		v    int
	}{{"cpuMillis", in.CPUMillis}, {"memoryMB", in.MemoryMB}, {"workspaceMB", in.WorkspaceMB}, {"sessionScratchMB", in.SessionScratchMB}} {
		if err := checkRuntimeLimitValue(f.name, f.v, capa); err != nil {
			return nil, err
		}
	}
	actor := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		old, err := loadRuntimeLimitDefaultsTx(ctx, tx)
		if err != nil {
			return nil, err
		}
		if err := store.PutSetting(ctx, tx, SettingRuntimeLimitsDefault, in, actor.String(), s.d.Now()); err != nil {
			return nil, err
		}
		val := map[string]any{"cpuMillis": in.CPUMillis, "memoryMB": in.MemoryMB, "workspaceMB": in.WorkspaceMB, "sessionScratchMB": in.SessionScratchMB}
		return &outcome{Value: val, Summary: map[string]any{"old": old, "new": in}}, nil
	})
}

func (s *Service) runtimeLimitsUserOut(ctx context.Context, tx pgx.Tx, user uuid.UUID) (map[string]any, error) {
	d, err := loadRuntimeLimitDefaultsTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	o, err := loadRuntimeLimitOverrideTx(ctx, tx, user)
	if err != nil {
		return nil, err
	}
	return map[string]any{"userId": user.String(), "override": o.out(), "effective": limitsOut(effectiveRuntimeLimits(d, o))}, nil
}

func requireLimitUserTx(ctx context.Context, tx pgx.Tx, user uuid.UUID) error {
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.users WHERE id = $1)`, user).Scan(&ok); err != nil {
		return fmt.Errorf("查询员工: %w", err)
	}
	if !ok {
		return notFound("员工")
	}
	return nil
}

func decodeLimitUser(c *contract.Call) (uuid.UUID, map[string]json.RawMessage, error) {
	var raw map[string]json.RawMessage
	if err := decodeArgs(c, &raw); err != nil {
		return uuid.Nil, nil, err
	}
	var id uuid.UUID
	if b, ok := raw["userId"]; ok {
		if err := json.Unmarshal(b, &id); err != nil {
			return uuid.Nil, nil, validation("userId", reasonInvalid, "userId 不是合法 UUID")
		}
	}
	if id == uuid.Nil {
		return uuid.Nil, nil, validation("userId", reasonRequired, "userId 必填")
	}
	return id, raw, nil
}

func (s *Service) runtimeLimitsUserGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.runtimeLimitsAdmin(ctx, c); err != nil {
		return nil, err
	}
	user, _, err := decodeLimitUser(c)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := requireLimitUserTx(ctx, tx, user); err != nil {
			return err
		}
		var e error
		out, e = s.runtimeLimitsUserOut(ctx, tx, user)
		return e
	}); err != nil {
		return nil, err
	}
	return result(out), nil
}

// writeRuntimeLimitOverrideTx 写入员工单独设置；三项都为空时删除该行。
func (s *Service) writeRuntimeLimitOverrideTx(ctx context.Context, tx pgx.Tx, user, actor uuid.UUID, o runtimeLimitOverride) error {
	if o.empty() {
		if _, err := tx.Exec(ctx, `DELETE FROM platform.user_runtime_limit WHERE user_id = $1`, user); err != nil {
			return fmt.Errorf("删除员工资源限额: %w", err)
		}
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO platform.user_runtime_limit (user_id, cpu_millis, memory_mb, workspace_mb, updated_by, updated_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (user_id) DO UPDATE SET cpu_millis = EXCLUDED.cpu_millis, memory_mb = EXCLUDED.memory_mb,
  workspace_mb = EXCLUDED.workspace_mb, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
		user, o.CPUMillis, o.MemoryMB, o.WorkspaceMB, actor, s.d.Now())
	if err != nil {
		return fmt.Errorf("写入员工资源限额: %w", err)
	}
	return nil
}

func (s *Service) runtimeLimitsUserSet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.runtimeLimitsAdmin(ctx, c); err != nil {
		return nil, err
	}
	user, raw, err := decodeLimitUser(c)
	if err != nil {
		return nil, err
	}
	capa := s.capacity(ctx)
	type change struct {
		set bool
		v   *int
	}
	changes := map[string]change{}
	for _, f := range []string{"cpuMillis", "memoryMB", "workspaceMB"} {
		b, ok := raw[f]
		if !ok {
			continue
		}
		var v *int
		if err := json.Unmarshal(b, &v); err != nil {
			return nil, validation(f, reasonInvalid, f+" 必须是整数或 null")
		}
		if v != nil {
			if err := checkRuntimeLimitValue(f, *v, capa); err != nil {
				return nil, err
			}
		}
		changes[f] = change{set: true, v: v}
	}
	actor := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := requireLimitUserTx(ctx, tx, user); err != nil {
			return nil, err
		}
		old, err := loadRuntimeLimitOverrideTx(ctx, tx, user)
		if err != nil {
			return nil, err
		}
		next := old
		apply := func(f string, dst **int) {
			if ch, ok := changes[f]; ok && ch.set {
				*dst = ch.v
			}
		}
		apply("cpuMillis", &next.CPUMillis)
		apply("memoryMB", &next.MemoryMB)
		apply("workspaceMB", &next.WorkspaceMB)
		if err := s.writeRuntimeLimitOverrideTx(ctx, tx, user, actor, next); err != nil {
			return nil, err
		}
		out, err := s.runtimeLimitsUserOut(ctx, tx, user)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: out, Ident: map[string]any{"userId": user.String()},
			Summary: map[string]any{"userId": user.String(), "old": old.out(), "new": next.out()}}, nil
	})
}

func (s *Service) runtimeLimitsUserClear(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.runtimeLimitsAdmin(ctx, c); err != nil {
		return nil, err
	}
	user, _, err := decodeLimitUser(c)
	if err != nil {
		return nil, err
	}
	actor := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if err := requireLimitUserTx(ctx, tx, user); err != nil {
			return nil, err
		}
		old, err := loadRuntimeLimitOverrideTx(ctx, tx, user)
		if err != nil {
			return nil, err
		}
		if err := s.writeRuntimeLimitOverrideTx(ctx, tx, user, actor, runtimeLimitOverride{}); err != nil {
			return nil, err
		}
		out, err := s.runtimeLimitsUserOut(ctx, tx, user)
		if err != nil {
			return nil, err
		}
		return &outcome{Value: out, Ident: map[string]any{"userId": user.String()},
			Summary: map[string]any{"userId": user.String(), "old": old.out(), "new": map[string]any{}}}, nil
	})
}

// applyRuntimeLimits 计算运行时所属员工的生效限额；与运行时行记录的值不同时回写（供 /admin/runtime 展示），并就地更新 rt。
// 读取失败时沿用运行时行上的值（不阻断命令）。
func (s *Service) applyRuntimeLimits(ctx context.Context, rt *UserRuntime) (sandbox.Limits, error) {
	limits, err := s.RuntimeLimitsFor(ctx, rt.UserID)
	if err != nil {
		s.d.Logger.WarnContext(ctx, "读取资源限额失败，沿用运行时记录的限额", "err", err)
		l := runtimeLimitsFromRow(rt)
		l.ScratchMB = sandbox.DefaultScratchMB
		return l, nil
	}
	limits.PidsLimit = rt.PidsLimit
	if limits.PidsLimit <= 0 {
		limits.PidsLimit = sandbox.DefaultPidsLimit
	}
	if limits.CPUMillis == rt.CPUMillis && limits.MemoryMB == rt.MemoryMB && limits.DiskMB == rt.DiskMB {
		return limits, nil
	}
	if err := s.runtimeTx(ctx, false, func(ctx context.Context, tx pgx.Tx) error {
		_, e := tx.Exec(ctx, `UPDATE platform.user_runtime SET cpu_millis = $2, memory_mb = $3, disk_mb = $4 WHERE id = $1`,
			rt.ID, limits.CPUMillis, limits.MemoryMB, limits.DiskMB)
		return e
	}); err != nil {
		return limits, fmt.Errorf("回写运行时资源限额: %w", err)
	}
	rt.CPUMillis, rt.MemoryMB, rt.DiskMB = limits.CPUMillis, limits.MemoryMB, limits.DiskMB
	return limits, nil
}
