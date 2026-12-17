package platform

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 用户隔离运行时能力（第 10.13 节 platform.runtime.*，第 20.2/20.2.6 节）：
//
//	platform.runtime.list       查询（仅界面，platform_admin）
//	platform.runtime.get        查询（另加 events: [{at, kind, actor?, detail?}]；platform_admin）
//	platform.runtime.stop       写（platform_admin）：停止运行时（杀进程组、删会话 upper、保留 workspace）
//	platform.runtime.reset      写（platform_admin）：销毁并重建会话运行时（保留 workspace）
//	platform.runtime.gc         写（platform_admin）：回收过期/已停止运行时 upper 与超过保留期的 workspace、清理过期出网记录
//	platform.runtime.egress     查询（platform_admin）：只读流量聚合
//	platform.runtime.mine       查询（任何已登录用户，只看本人）：运行环境可用性、工作区磁盘用量与活跃会话（ADR-188）
//
// 权限：authz.go 的默认 Requirement 为 RequirePlatformAdmin（未登记的能力默认仅平台管理员），
// 因此 lead 无需在 authz.go 手工登记；handler 内仍做 platform_admin 二次校验（直接调 handler 的测试与纵深防御）。
// 依赖注入：lead 在 platform.New 后调用 svc.SetRuntimeEngine(engine)（cmd/zeokeel/runtime.go 的 setupRuntime 已封装）；
// 未注入或 Enabled=false 时全部 runtime.* 返回 unavailable（20.2.5 显式禁用/不静默失败）。
//
// 示例 ID（供示例契约测试与 seedRuntimeExamples 共用；输出示例为示意，契约测试校验 outputSchema）。
const (
	exRuntimeRunning      = "0193a5c0-0000-7000-8000-00000000f001"
	exRuntimeStopped      = "0193a5c0-0000-7000-8000-00000000f002"
	exRuntimeStoppable    = "0193a5c0-0000-7000-8000-00000000f003"
	exRuntimeResettable   = "0193a5c0-0000-7000-8000-00000000f004"
	exRuntimeSession      = "0193a5c0-0000-7000-8000-00000000f011"
	exRuntimeConversation = "0193a5c0-0000-7000-8000-00000000f201"
	exRuntimeTask         = "0193a5c0-0000-7000-8000-00000000f101"
)

const (
	runtimeStateEnum     = `{"type":"string","enum":["absent","creating","running","stopped","resetting","failed"]}`
	runtimeEventKindEnum = `{"type":"string","enum":["create","start","stop","reset","kill","fail","expire"]}`
	runtimeItemProps     = `"id":` + uuidType + `,"userId":` + uuidType + `,"sessionId":` + uuidType + `,"state":` + runtimeStateEnum +
		`,"hostUid":{"type":"integer"},"baseImage":{"type":"string"},"cpuMillis":{"type":"integer"},"memoryMb":{"type":"integer"},` +
		`"diskMb":{"type":"integer"},"pidsLimit":{"type":"integer"},"lastActiveAt":` + dateTime + `,"expiresAt":` + dateTime + `,"createdAt":` + dateTime +
		`,"usedMB":{"type":"integer","minimum":0},"limitMB":{"type":"integer","minimum":0}`
)

var runtimeItemRequired = []string{"id", "userId", "sessionId", "state", "hostUid", "baseImage", "cpuMillis", "memoryMb", "diskMb", "pidsLimit", "lastActiveAt", "expiresAt", "createdAt"}

func runtimeItemSchema() string { return outSchema(runtimeItemProps, runtimeItemRequired...) }

func runtimeEventSchema() string {
	return outSchema(`"at":`+dateTime+`,"kind":`+runtimeEventKindEnum+`,"actor":{"type":["string","null"],"format":"uuid"},"detail":{}`, "at", "kind")
}

func runtimeEgressItemSchema() string {
	return outSchema(`"taskId":`+uuidType+`,"userId":`+uuidType+`,"host":{"type":"string"},"port":{"type":"integer"},`+
		`"requestCount":{"type":"integer"},"bytesOut":{"type":"integer"},"bytesIn":{"type":"integer"},"firstAt":`+dateTime+`,"lastAt":`+dateTime,
		"taskId", "userId", "host", "port", "requestCount", "bytesOut", "bytesIn", "firstAt", "lastAt")
}

// runtimeToOut 把 UserRuntime 映射为 10.13 规定的 list/get 项字段（camelCase）。
func runtimeToOut(rt *UserRuntime) map[string]any {
	out := map[string]any{
		"id": rt.ID.String(), "userId": rt.UserID.String(), "sessionId": rt.SessionID.String(), "state": string(rt.State),
		"hostUid": rt.HostUID, "baseImage": rt.BaseImage, "cpuMillis": rt.CPUMillis, "memoryMb": rt.MemoryMB,
		"diskMb": rt.DiskMB, "pidsLimit": rt.PidsLimit,
		"lastActiveAt": rt.LastActiveAt.UTC(), "expiresAt": rt.ExpiresAt.UTC(), "createdAt": rt.CreatedAt.UTC(),
		"limitMB": rt.DiskMB,
	}
	// 磁盘用量（ADR-188）：周期维护/执行前测量的缓存值；尚未测量时不输出 usedMB（界面显示「统计中」）。
	if u, ok := cachedRuntimeDisk(rt.ID); ok {
		out["usedMB"] = u.UsedMB()
	}
	return out
}

func runtimeEventsToOut(events []RuntimeEvent) []any {
	out := make([]any, 0, len(events))
	for _, ev := range events {
		m := map[string]any{"at": ev.At.UTC(), "kind": ev.Kind}
		if ev.Actor != nil {
			m["actor"] = ev.Actor.String()
		}
		if len(ev.Detail) > 0 {
			m["detail"] = ev.Detail
		}
		out = append(out, m)
	}
	return out
}

func runtimeEgressToOut(items []runtimeEgressItem) []any {
	out := make([]any, 0, len(items))
	for _, it := range items {
		out = append(out, map[string]any{
			"taskId": it.TaskID.String(), "userId": it.UserID.String(), "host": it.Host, "port": it.Port,
			"requestCount": it.RequestCount, "bytesOut": it.BytesOut, "bytesIn": it.BytesIn,
			"firstAt": it.FirstAt.UTC(), "lastAt": it.LastAt.UTC(),
		})
	}
	return out
}

// runtimeAdminOnly 校验 platform_admin（authz.go 默认已是 RequirePlatformAdmin；handler 内二次校验）。
func (s *Service) runtimeAdminOnly(ctx context.Context, c *contract.Call, msg string) error {
	if c == nil || c.Principal == nil || c.Principal.UserID == uuid.Nil {
		return contract.Errorf(contract.CodeUnauthenticated, "未认证")
	}
	return s.requirePlatformAdmin(ctx, c.Principal.UserID, msg)
}

// runtimeSpecs 返回 7 个运行时能力（含员工自助的 platform.runtime.mine）（lead 在 specs.go 的 Specs() 中加入 s.runtimeSpecs()）。
func (s *Service) runtimeSpecs() []contract.CapabilitySpec {
	// 列表项额外带 endReason（已停止 / 失败运行时的回收原因，U15）
	listItem := outSchema(runtimeItemProps+`,"endReason":{"type":"string"}`, runtimeItemRequired...)
	listOut := outSchema(`"items":{"type":"array","items":`+listItem+`},"nextCursor":{"type":"string"}`, "items")
	getOut := outSchema(runtimeItemProps+`,"events":{"type":"array","items":`+runtimeEventSchema()+`}`, append(runtimeItemRequired, "events")...)
	stopOut := outSchema(`"runtimeId":`+uuidType+`,"state":`+runtimeStateEnum, "runtimeId", "state")
	gcOut := outSchema(`"deleted":{"type":"integer","minimum":0},"freedBytes":{"type":"integer","minimum":0}`, "deleted", "freedBytes")
	egressOut := outSchema(`"items":{"type":"array","items":`+runtimeEgressItemSchema()+`},"nextCursor":{"type":"string"}`, "items")
	listIn := `"userId":` + uuidType + `,"state":` + runtimeStateEnum + `,"limit":{"type":"integer","minimum":1,"maximum":200},"cursor":{"type":"string"}`
	getIn := `"runtimeId":` + uuidType
	egressIn := `"taskId":` + uuidType + `,"userId":` + uuidType + `,"host":{"type":"string","minLength":1,"maxLength":255},"from":` + dateTime + `,"to":` + dateTime + `,"limit":{"type":"integer","minimum":1,"maximum":200},"cursor":{"type":"string"}`

	item := `{"id":"` + exRuntimeRunning + `","userId":"` + exAdminUser + `","sessionId":"` + exRuntimeSession + `","state":"running","hostUid":165530,"baseImage":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","cpuMillis":1000,"memoryMb":1024,"diskMb":2048,"pidsLimit":256,"lastActiveAt":"2026-12-14T09:05:00Z","expiresAt":"2026-12-14T17:00:00Z","createdAt":"2026-12-14T09:00:00Z"}`
	egressItem := `{"taskId":"` + exRuntimeTask + `","userId":"` + exAdminUser + `","host":"api.example.com","port":443,"requestCount":3,"bytesOut":300,"bytesIn":110,"firstAt":"2026-12-14T09:04:00Z","lastAt":"2026-12-14T09:05:00Z"}`

	runtimeList := querySpec("platform.runtime.list", "列出用户隔离运行时",
		"列出会话级用户隔离运行时（第 20.2 节；仅界面，平台管理员）。可按 userId、state 过滤，按 lastActiveAt 降序游标分页（limit 1–200，默认 50）。"+
			"运行时来自 platform.user_runtime（会话级；TTL 默认 8h；同一用户不同会话使用不同 hostUid）。runtime.enabled=false 或未通过 doctor 时返回 unavailable。",
		listIn, listOut, s.runtimeList,
		ex("列出运行时", `{}`, `{"items":[`+item+`]}`))

	runtimeGet := querySpec("platform.runtime.get", "查看用户隔离运行时",
		"读取单个用户隔离运行时及其事件时间线（create/start/stop/reset/kill/fail/expire；按时间升序）。仅平台管理员。不存在返回 not_found；runtime 未启用返回 unavailable。",
		getIn, getOut, s.runtimeGet,
		ex("查看运行时与事件", `{"runtimeId":"`+exRuntimeRunning+`"}`,
			`{`+item[1:len(item)-1]+`,"events":[{"at":"2026-12-14T09:00:00Z","kind":"create","detail":{"baseImage":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","hostUid":165530}},{"at":"2026-12-14T09:00:01Z","kind":"start","detail":{"hostUid":165530}}]}`))

	runtimeStop := mutationSpec("platform.runtime.stop", "停止用户隔离运行时",
		"停止会话级运行时：取消在途执行（杀整个进程组）、删除会话级 upper 目录（保留用户级 workspace）、释放 host_uid（可被新会话复用）、写入 stop 事件。仅平台管理员；对已停止/失败运行时幂等返回当前状态。",
		contract.RiskHigh, true, getIn, stopOut, []string{"runtimeId"}, s.runtimeStop,
		ex("停止运行时", `{"runtimeId":"`+exRuntimeStoppable+`"}`, `{"runtimeId":"`+exRuntimeStoppable+`","state":"stopped"}`))

	runtimeReset := mutationSpec("platform.runtime.reset", "重置用户隔离运行时",
		"销毁并重建会话级运行时：复用同一行、分配新 host_uid（尽量不同于旧 uid）、删除旧 upper、重新准备目录；用户级 workspace 保留（属主切到新 uid）。仅平台管理员。",
		contract.RiskHigh, true, getIn, stopOut, []string{"runtimeId"}, s.runtimeReset,
		ex("重置运行时", `{"runtimeId":"`+exRuntimeResettable+`"}`, `{"runtimeId":"`+exRuntimeResettable+`","state":"running"}`))

	runtimeGC := mutationSpec("platform.runtime.gc", "回收用户隔离运行时",
		"回收过期/已停止运行时的会话级 upper 目录与超过保留期（runtime.egress.retention_days）且无活跃运行时的用户级 workspace，并清理过期出网记录；dryRun=true 只统计不删除。仅平台管理员。",
		contract.RiskHigh, true, `"dryRun":{"type":"boolean"}`, gcOut, nil, s.runtimeGC,
		ex("统计将回收的内容（dryRun）", `{"dryRun":true}`, `{"deleted":0,"freedBytes":0}`))

	runtimeEgress := querySpec("platform.runtime.egress", "查询沙箱出网流量",
		"只读聚合查询 platform.sandbox_egress：按 (taskId, host, port) 求和 requestCount、bytesOut、bytesIn，返回 firstAt/lastAt。"+
			"可按 taskId、userId、host 过滤，from（含）/to（不含）按 firstAt 过滤；按 lastAt 降序游标分页（limit 1–200，默认 50）。仅平台管理员。"+
			"记录不包含 URL 路径与正文（不解密 TLS，第 20.2.6 节）。runtime 未启用返回 unavailable。",
		egressIn, egressOut, s.runtimeEgress,
		ex("按任务查询出网流量", `{"taskId":"`+exRuntimeTask+`"}`, `{"items":[`+egressItem+`]}`))

	runtimeMine := querySpec("platform.runtime.mine", "查看我的运行环境",
		"员工查看本人的运行环境（助理执行命令的隔离沙箱）：是否可用、工作区磁盘用量（usedMB / limitMB / full）与当前活跃的会话运行时。"+
			"工作区已满时助理无法再执行命令，需要清理文件。运行时未启用时返回 enabled=false 与原因（不报错）。任何已登录用户只能看到自己的。",
		``, runtimeMineOut(), s.runtimeMine,
		ex("查看我的运行环境", `{}`, `{"enabled":true,"workspace":{"usedMB":120,"limitMB":2048,"full":false},"runtimes":[{"id":"`+exRuntimeRunning+`","sessionId":"`+exRuntimeSession+`","state":"running","lastActiveAt":"2026-12-14T09:05:00Z","expiresAt":"2026-12-14T17:00:00Z","usedMB":120,"limitMB":2048}]}`))

	return []contract.CapabilitySpec{runtimeList, runtimeGet, runtimeStop, runtimeReset, runtimeGC, runtimeEgress, runtimeMine}
}

func (s *Service) runtimeList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.runtimeAdminOnly(ctx, c, "仅平台管理员可查看用户隔离运行时"); err != nil {
		return nil, err
	}
	if _, _, err := s.requireRuntimeAvailable(); err != nil {
		return nil, err
	}
	var in struct {
		UserID *uuid.UUID   `json:"userId"`
		State  RuntimeState `json:"state"`
		Limit  int          `json:"limit"`
		Cursor string       `json:"cursor"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	items, next, err := s.ListRuntimes(ctx, RuntimeListFilter{UserID: in.UserID, State: in.State, Limit: in.Limit, Cursor: in.Cursor})
	if err != nil {
		return nil, err
	}
	out := map[string]any{"items": make([]any, 0, len(items))}
	arr := out["items"].([]any)
	reasons, err := s.runtimeEndReasons(ctx, items)
	if err != nil {
		return nil, err
	}
	for i := range items {
		o := runtimeToOut(&items[i])
		if r, ok := reasons[items[i].ID]; ok {
			o["endReason"] = r
		}
		arr = append(arr, o)
	}
	out["items"] = arr
	if next != "" {
		out["nextCursor"] = next
	}
	return result(out), nil
}

func (s *Service) runtimeGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.runtimeAdminOnly(ctx, c, "仅平台管理员可查看用户隔离运行时"); err != nil {
		return nil, err
	}
	if _, _, err := s.requireRuntimeAvailable(); err != nil {
		return nil, err
	}
	var in struct {
		RuntimeID uuid.UUID `json:"runtimeId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.RuntimeID == uuid.Nil {
		return nil, validation("runtimeId", reasonRequired, "runtimeId 必填")
	}
	rt, events, err := s.GetRuntime(ctx, in.RuntimeID)
	if err != nil {
		return nil, err
	}
	out := runtimeToOut(rt)
	out["events"] = runtimeEventsToOut(events)
	return result(out), nil
}

func (s *Service) runtimeStop(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.runtimeAdminOnly(ctx, c, "仅平台管理员可停止用户隔离运行时"); err != nil {
		return nil, err
	}
	eng, _, err := s.requireRuntimeAvailable()
	if err != nil {
		return nil, err
	}
	var in struct {
		RuntimeID uuid.UUID `json:"runtimeId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.RuntimeID == uuid.Nil {
		return nil, validation("runtimeId", reasonRequired, "runtimeId 必填")
	}
	actor := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		rt, err := s.stopRuntimeTx(ctx, tx, eng, in.RuntimeID, &actor)
		if err != nil {
			return nil, err
		}
		val := map[string]any{"runtimeId": rt.ID.String(), "state": string(rt.State)}
		return &outcome{Value: val, Ident: val, Summary: val}, nil
	})
}

func (s *Service) runtimeReset(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.runtimeAdminOnly(ctx, c, "仅平台管理员可重置用户隔离运行时"); err != nil {
		return nil, err
	}
	eng, settings, err := s.requireRuntimeAvailable()
	if err != nil {
		return nil, err
	}
	var in struct {
		RuntimeID uuid.UUID `json:"runtimeId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	if in.RuntimeID == uuid.Nil {
		return nil, validation("runtimeId", reasonRequired, "runtimeId 必填")
	}
	actor := c.Principal.UserID
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		rt, err := s.resetRuntimeTx(ctx, tx, eng, settings, in.RuntimeID, &actor)
		if err != nil {
			return nil, err
		}
		val := map[string]any{"runtimeId": rt.ID.String(), "state": string(rt.State)}
		return &outcome{Value: val, Ident: val, Summary: val}, nil
	})
}

func (s *Service) runtimeGC(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.runtimeAdminOnly(ctx, c, "仅平台管理员可回收用户隔离运行时"); err != nil {
		return nil, err
	}
	eng, settings, err := s.requireRuntimeAvailable()
	if err != nil {
		return nil, err
	}
	var in struct {
		DryRun bool `json:"dryRun"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	return s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		res, err := s.runtimeGCTx(ctx, tx, eng, settings, in.DryRun)
		if err != nil {
			return nil, err
		}
		val := map[string]any{"deleted": res.Deleted, "freedBytes": res.FreedBytes}
		summary := map[string]any{"deleted": res.Deleted, "freedBytes": res.FreedBytes, "dryRun": in.DryRun, "egressDeleted": res.EgressDeleted}
		return &outcome{Value: val, Ident: val, Summary: summary}, nil
	})
}

func (s *Service) runtimeEgress(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	if err := s.runtimeAdminOnly(ctx, c, "仅平台管理员可查看沙箱出网流量"); err != nil {
		return nil, err
	}
	if _, _, err := s.requireRuntimeAvailable(); err != nil {
		return nil, err
	}
	var in struct {
		TaskID *uuid.UUID `json:"taskId"`
		UserID *uuid.UUID `json:"userId"`
		Host   string     `json:"host"`
		From   *time.Time `json:"from"`
		To     *time.Time `json:"to"`
		Limit  int        `json:"limit"`
		Cursor string     `json:"cursor"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	items, next, err := s.queryRuntimeEgress(ctx, runtimeEgressFilter{
		TaskID: in.TaskID, UserID: in.UserID, Host: in.Host, From: in.From, To: in.To, Limit: in.Limit, Cursor: in.Cursor,
	})
	if err != nil {
		return nil, err
	}
	out := map[string]any{"items": runtimeEgressToOut(items)}
	if next != "" {
		out["nextCursor"] = next
	}
	return result(out), nil
}

// runtimeEndReasons 返回列表中已停止 / 失败运行时的回收原因（U15，ADR-366）；运行中的不返回。
func (s *Service) runtimeEndReasons(ctx context.Context, items []UserRuntime) (map[uuid.UUID]string, error) {
	var ids []uuid.UUID
	for _, it := range items {
		if it.State == RuntimeStateStopped || it.State == RuntimeStateFailed {
			ids = append(ids, it.ID)
		}
	}
	out := map[uuid.UUID]string{}
	if len(ids) == 0 {
		return out, nil
	}
	err := s.runtimeTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, runtimeReclaimQ("end_reasons"), ids)
		if err != nil {
			return fmt.Errorf("读取运行时回收原因: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var reason string
			if err := rows.Scan(&id, &reason); err != nil {
				return fmt.Errorf("读取运行时回收原因: %w", err)
			}
			out[id] = reason
		}
		return rows.Err()
	})
	return out, err
}
