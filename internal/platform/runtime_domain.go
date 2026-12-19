package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 用户隔离运行时的平台领域（第 20.2.2/20.2.4/20.2.5/20.2.6、20.3.12 节；迁移 0015）。
//
// 职责边界：
//   - 本文件负责 platform.user_runtime / user_runtime_event / sandbox_exec_result 的 DB 读写、
//     uid 分配（runtime.uid_range；每用户固定 uid，platform.runtime_uid，ADR-315）、状态迁移与事件、
//     审计 platform.runtime.exec；
//   - 真实隔离执行与文件系统操作经 RuntimeEngine（生产 = SandboxEngine）完成；fake 引擎用于 DB/状态/能力测试；
//   - 会话级运行时 TTL 默认 8h；过期/停止/重置/GC 策略见各函数注释与 README/报告。

// 运行时状态（platform.user_runtime.state 的 CHECK 取值）。
const (
	RuntimeStateAbsent    RuntimeState = "absent"
	RuntimeStateCreating  RuntimeState = "creating"
	RuntimeStateRunning   RuntimeState = "running"
	RuntimeStateStopped   RuntimeState = "stopped"
	RuntimeStateResetting RuntimeState = "resetting"
	RuntimeStateFailed    RuntimeState = "failed"
)

// 运行时事件类型（platform.user_runtime_event.kind 的 CHECK 取值）。
const (
	RuntimeEventCreate = "create"
	RuntimeEventStart  = "start"
	RuntimeEventStop   = "stop"
	RuntimeEventReset  = "reset"
	RuntimeEventKill   = "kill"
	RuntimeEventFail   = "fail"
	RuntimeEventExpire = "expire"
)

// RuntimeState 是会话级运行时状态。
type RuntimeState string

// Valid 判断状态是否合法。
func (s RuntimeState) Valid() bool {
	switch s {
	case RuntimeStateAbsent, RuntimeStateCreating, RuntimeStateRunning, RuntimeStateStopped, RuntimeStateResetting, RuntimeStateFailed:
		return true
	}
	return false
}

// active 表示占用 host_uid 的活跃状态（与 ux_runtime_host_uid_active 的 WHERE 条件一致）。
func (s RuntimeState) active() bool {
	return s == RuntimeStateCreating || s == RuntimeStateRunning || s == RuntimeStateResetting
}

// terminal 表示终态（不再执行命令、不占用 host_uid）。
func (s RuntimeState) terminal() bool {
	return s == RuntimeStateStopped || s == RuntimeStateFailed || s == RuntimeStateAbsent
}

// runtimeTransitions 是合法状态迁移表（与 20.2.4 状态集一致；用于自检/测试与文档）。
// 说明：
//   - 新会话创建：absent → creating → running（失败 creating → failed）；
//   - 停止：creating/running/resetting → stopped；
//   - 重置：先置 stopped 释放旧 uid（running/creating/resetting → stopped），再 stopped → resetting → running，
//     失败 resetting → failed（20.2.4：重置复用同一行前必须先把旧状态改为 stopped/failed 再占用新 uid）；
//   - 过期：active → stopped（事件 expire）；僵死 creating/resetting → failed（事件 fail）；
//   - 终态行再次 ensure 时复用：stopped/failed/absent → resetting → running（事件 reset + start）。
//
// bounded: 只读常量表，初始化后不再写入。
var runtimeTransitions = map[RuntimeState][]RuntimeState{
	RuntimeStateAbsent:    {RuntimeStateCreating, RuntimeStateStopped, RuntimeStateResetting},
	RuntimeStateCreating:  {RuntimeStateRunning, RuntimeStateFailed, RuntimeStateStopped},
	RuntimeStateRunning:   {RuntimeStateStopped, RuntimeStateResetting, RuntimeStateFailed},
	RuntimeStateResetting: {RuntimeStateRunning, RuntimeStateFailed, RuntimeStateStopped},
	RuntimeStateStopped:   {RuntimeStateResetting, RuntimeStateFailed, RuntimeStateStopped},
	RuntimeStateFailed:    {RuntimeStateResetting, RuntimeStateStopped},
}

// runtimeCanTransition 判断状态迁移是否合法（同一状态视为幂等允许）。
func runtimeCanTransition(from, to RuntimeState) bool {
	if from == to {
		return true
	}
	for _, s := range runtimeTransitions[from] {
		if s == to {
			return true
		}
	}
	return false
}

// runtimeStaleActive 是 creating/resetting 超过该时长仍未完成时视为僵死（孤儿）运行时的阈值。
const runtimeStaleActive = 10 * time.Minute

// runtimeTerminalTaskStates 是不可再执行命令的任务终态（20.3.4）。
// bounded: 只读常量表，初始化后不再写入。
var runtimeTerminalTaskStates = map[string]bool{"done": true, "failed": true, "cancelled": true}

var runtimeBaseImageRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// UserRuntime 是 platform.user_runtime 一行的领域视图（20.2.4）。
type UserRuntime struct {
	ID               uuid.UUID
	UserID           uuid.UUID
	SessionID        uuid.UUID
	State            RuntimeState
	RootfsDir        string
	UpperDir         string
	WorkspaceDir     string
	HostUID          int
	HostGID          int
	BaseImage        string
	CPUMillis        int
	MemoryMB         int
	DiskMB           int
	PidsLimit        int
	OwnerInstance    *uuid.UUID
	LastActiveAt     time.Time
	SessionStartedAt time.Time
	ExpiresAt        time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// RuntimeEvent 是 platform.user_runtime_event 的一行（get 的 events 项：{at, kind, actor?, detail?}）。
type RuntimeEvent struct {
	At     time.Time       `json:"at"`
	Kind   string          `json:"kind"`
	Actor  *uuid.UUID      `json:"actor,omitempty"`
	Detail json.RawMessage `json:"detail,omitempty"`
}

// EnsureRuntimeInput 是 EnsureRuntime 的输入：按会话（sessionId）获取或创建会话级运行时。
// 已存在且 running 未过期 → 复用并刷新 last_active_at；终态或已过期 → 复用同一行重置（新 uid、清理旧 upper、保留 workspace）。
type EnsureRuntimeInput struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
	Actor     *uuid.UUID
	BaseImage string          // 可选：覆盖基础镜像摘要；空则用 RuntimeSettings.BaseImage 或自动发现
	Limits    *sandbox.Limits // 可选：覆盖资源限额；空则用 sandbox 默认（1000m/1024MB/2048MB/256）
}

// RuntimeListFilter 是 ListRuntimes 的过滤条件。
type RuntimeListFilter struct {
	UserID *uuid.UUID
	State  RuntimeState
	Limit  int
	Cursor string
}

// RuntimeExecInput 是一次沙箱命令执行的输入（内部 API；供 Agent 循环/调度器/任务卡执行调用）。
type RuntimeExecInput struct {
	UserID    uuid.UUID
	SessionID *uuid.UUID // 与 RuntimeID 二选一：给出 SessionID 时先 EnsureRuntime（会话级复用/重建）
	RuntimeID *uuid.UUID
	TaskID    *uuid.UUID // 可选：绑定 Agent 任务卡（sandbox_exec_result.task_id、审计与任务状态校验）
	Actor     *uuid.UUID // 可选：触发者（审计 user_id 与事件 actor）；空则记为 UserID
	Command   []string
	Env       []string
	WorkDir   string
	Timeout   time.Duration
	Hostname  string
	// Connectors 为 true 时挂载开放给本人的连接器目录（ADR-385；ADR-403 起只有 connector_run 与连接器授权登录挂载，普通 bash 看不到连接器程序）。
	Connectors bool
	// Process 非空表示长驻进程（命令型自定义连接，ADR-414）：stdin / stdout / stderr 接到调用方，命令一直运行到
	// 自己退出、超时或运行时被停止 / 回收。长驻进程占着本运行时的执行锁，但不算"在途命令"（空闲回收另看在途调用）。
	Process *RuntimeProcessIO
}

// RuntimeProcessIO 是长驻进程的标准输入输出（ADR-414）。Stdin 必须是 *os.File（os.Pipe 的读端）；
// Stdout / Stderr 在复制 goroutine 里写入，必须持续消费。
type RuntimeProcessIO struct {
	Stdin  *os.File
	Stdout io.Writer
	Stderr io.Writer
}

// RuntimeExecResult 是一次沙箱执行在平台侧的结果（已落 sandbox_exec_result 与审计）。
type RuntimeExecResult struct {
	ExecID      uuid.UUID `json:"execId"`
	RuntimeID   uuid.UUID `json:"runtimeId"`
	ExitCode    int       `json:"exitCode"`
	TimedOut    bool      `json:"timedOut"`
	Canceled    bool      `json:"canceled"`
	DurationMS  int64     `json:"durationMs"`
	StdoutHead  string    `json:"stdoutHead"`
	StdoutTail  string    `json:"stdoutTail"`
	StderrHead  string    `json:"stderrHead"`
	StderrTail  string    `json:"stderrTail"`
	StdoutBytes int64     `json:"stdoutBytes"`
	StderrBytes int64     `json:"stderrBytes"`
	StartedAt   time.Time `json:"startedAt"`
	EndedAt     time.Time `json:"endedAt"`
	Warnings    []string  `json:"warnings,omitempty"`
	// EgressRequests 是本次命令执行期间经平台出网代理的访问次数（ADR-241；0 = 没有出网）。
	EgressRequests int64 `json:"egressRequests,omitempty"`
	// StdoutFile / StderrFile 是超过摘要的完整输出在工作区内的相对路径（ADR-297；未超过为空）。
	StdoutFile string `json:"stdoutFile,omitempty"`
	StderrFile string `json:"stderrFile,omitempty"`
}

// RuntimeGCResult 是 GC 的结果（能力输出只用 deleted/freedBytes；CLI 额外打印 paths 与 egressDeleted）。
type RuntimeGCResult struct {
	Deleted       int      `json:"deleted"`       // 删除（或 dryRun 将删除）的目录数：会话 upper 目录 + 过期 workspace 目录
	FreedBytes    int64    `json:"freedBytes"`    // 对应目录释放（或 dryRun 将释放）的字节数（普通文件大小之和）
	Paths         []string `json:"-"`             // 涉及路径（排序；供 CLI 打印）
	EgressDeleted int64    `json:"egressDeleted"` // 保留期外删除（或 dryRun 将删除）的 sandbox_egress 行数
}

// runtimeSelectCols 是 user_runtime 的列清单（与 scanRuntimeRow 顺序一致）。
const runtimeSelectCols = `id, user_id, session_id, state, rootfs_dir, upper_dir, workspace_dir, host_uid, host_gid, base_image,
 cpu_millis, memory_mb, disk_mb, pids_limit, owner_instance, last_active_at, session_started_at, expires_at, created_at, updated_at`

//
// ---- 基础工具 ----
//

func jsonOrNil(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

func truncateRuntimeText(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	// 尽量按 rune 边界截断，避免切断 UTF-8
	b := []byte(s)
	cut := limit
	for cut > 0 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	return string(b[:cut]) + "…"
}

func summarizeRuntimeCommand(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	// 仅记录 argv（不含环境变量）；命令摘要截断到 2048 字节（完整 argv 可能含长脚本）。
	return truncateRuntimeText(strings.Join(argv, " "), 2048)
}

// runtimeAuditOutputMax 是审计中截断输出（stdout/stderr head）的最大字节数。
const runtimeAuditOutputMax = 1024

//
// ---- 行读取/扫描 ----
//

func scanRuntimeRow(row pgx.Row) (*UserRuntime, error) {
	var rt UserRuntime
	var state string
	err := row.Scan(&rt.ID, &rt.UserID, &rt.SessionID, &state, &rt.RootfsDir, &rt.UpperDir, &rt.WorkspaceDir,
		&rt.HostUID, &rt.HostGID, &rt.BaseImage, &rt.CPUMillis, &rt.MemoryMB, &rt.DiskMB, &rt.PidsLimit,
		&rt.OwnerInstance, &rt.LastActiveAt, &rt.SessionStartedAt, &rt.ExpiresAt, &rt.CreatedAt, &rt.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取运行时: %w", err)
	}
	rt.State = RuntimeState(state)
	return &rt, nil
}

func getRuntimeRow(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (*UserRuntime, error) {
	q := `SELECT ` + runtimeSelectCols + ` FROM platform.user_runtime WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanRuntimeRow(tx.QueryRow(ctx, q, id))
}

func getRuntimeForSession(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, forUpdate bool) (*UserRuntime, error) {
	q := `SELECT ` + runtimeSelectCols + ` FROM platform.user_runtime WHERE session_id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanRuntimeRow(tx.QueryRow(ctx, q, sessionID))
}

func runtimeLimitsFromRow(rt *UserRuntime) sandbox.Limits {
	return sandbox.Limits{CPUMillis: rt.CPUMillis, MemoryMB: rt.MemoryMB, PidsLimit: rt.PidsLimit, DiskMB: rt.DiskMB}
}

// runtimePaths 按 20.2.2 布局计算会话路径（rootfs/<sha>、users/<user>/workspace、users/<user>/sessions/<runtime>/upper）。
func runtimePaths(settings RuntimeSettings, userID, runtimeID, baseImage string) (sandbox.SessionPaths, error) {
	l := sandbox.Layout{RootfsDir: settings.RootfsDir, UsersDir: settings.UsersDir}
	p, err := l.SessionPaths(sandbox.Session{UserID: userID, RuntimeID: runtimeID, BaseImage: baseImage})
	if err != nil {
		return sandbox.SessionPaths{}, contract.Wrap(contract.CodeInternal, err, "计算运行时目录失败")
	}
	return p, nil
}

// runtimeSessionDir 返回会话级目录（sessions/<runtime>；upper 为其下 upper/，随会话销毁整目录删除）。
func runtimeSessionDir(rt *UserRuntime) string {
	if rt.UpperDir != "" {
		return filepath.Dir(rt.UpperDir)
	}
	return ""
}

// resolveRuntimeBaseImage 解析基础镜像摘要：显式给出 > 设置 > 在 RootfsDir 下自动发现唯一一个 sha256 目录。
func resolveRuntimeBaseImage(settings RuntimeSettings, requested string) (string, error) {
	if requested != "" {
		if !runtimeBaseImageRe.MatchString(requested) {
			return "", contract.Errorf(contract.CodeInvalidInput, "baseImage 必须为 64 位小写十六进制 sha256")
		}
		return requested, nil
	}
	if settings.BaseImage != "" {
		if !runtimeBaseImageRe.MatchString(settings.BaseImage) {
			return "", contract.Errorf(contract.CodeUnavailable, "runtime.base_image 配置非法：%q", settings.BaseImage)
		}
		return settings.BaseImage, nil
	}
	entries, err := os.ReadDir(settings.RootfsDir)
	if err != nil {
		return "", runtimeUnavailable(fmt.Sprintf("基础镜像目录 %q 不可用：%v", settings.RootfsDir, err),
			"检查 sandbox.img 只读 loop 挂载日志，或在 runtime.base_image 指定 sha256 目录名")
	}
	var found []string
	for _, e := range entries {
		if e.IsDir() && runtimeBaseImageRe.MatchString(e.Name()) {
			found = append(found, e.Name())
		}
	}
	sort.Strings(found)
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return "", runtimeUnavailable(fmt.Sprintf("未找到基础镜像：%q 下没有 64 位 sha256 目录", settings.RootfsDir),
			"检查 sandbox.img 只读 loop 挂载日志，或在 runtime.base_image 指定 sha256 目录名")
	default:
		return "", runtimeUnavailable(fmt.Sprintf("基础镜像不唯一（%q 下有 %d 个 sha256 目录：%s）", settings.RootfsDir, len(found), strings.Join(found, "、")),
			"在 runtime.base_image 指定本次使用的基础镜像摘要")
	}
}

//
// ---- uid 池 ----
//

// allocateRuntimeUID 从区间内选第一个未被 used 占用的 uid；若给出 exclude（重置时排除旧 uid 以尽量换新 uid），
// 优先跳过 exclude；仅当区间内没有其他空闲 uid 时才允许复用 exclude 中的 uid。
func allocateRuntimeUID(bounds sandbox.UIDBounds, used, exclude map[uint32]bool) (uint32, bool) {
	for id := bounds.Min; ; id++ {
		if !used[id] && !exclude[id] {
			return id, true
		}
		if id == bounds.Max {
			break
		}
	}
	if len(exclude) > 0 {
		for id := bounds.Min; ; id++ {
			if !used[id] {
				return id, true
			}
			if id == bounds.Max {
				break
			}
		}
	}
	return 0, false
}

func runtimeUIDExhausted(settings RuntimeSettings) *contract.Error {
	e := contract.Errorf(contract.CodeUnavailable, "运行时 uid 池已耗尽（区间 %d-%d 内的 uid 均已分配给员工）", settings.UIDBounds.Min, settings.UIDBounds.Max)
	e.Retryable = true
	e.Hint = "每位员工固定占用一个 uid（ADR-315）：扩大 runtime.uid_range 后重启"
	return e
}

// runtimeIsRetryableUnique 判断错误是否为并发唯一约束冲突（活跃 host_uid 或 session_id），可重试。
func runtimeIsRetryableUnique(err error) bool {
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "23505" {
		return false
	}
	switch pe.ConstraintName {
	case "ux_runtime_host_uid_active", "user_runtime_session_id_key", "user_runtime_pkey",
		"runtime_uid_pkey", "runtime_uid_host_uid_key": // 每用户固定 uid 并发首次登记（ADR-315）
		return true
	}
	return strings.Contains(pe.ConstraintName, "user_runtime")
}
