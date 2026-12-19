package sandbox

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/run"
	"golang.org/x/sys/unix"
)

// BridgeHandler 是 zeokeel-call 桥转发到平台后的处理函数：由 cmd/zeokeel 适配到 registry.Invoke
// （以任务卡身份 Principal 与 allowedCaps 走完整能力管道，规格 20.3.11）。
type BridgeHandler func(ctx context.Context, taskID, capability string, input json.RawMessage) (json.RawMessage, error)

// BridgeTask 是一个任务的桥绑定信息（20.3.11：每任务一个专属 socket + 随机 token + host_uid + allowedCaps）。
type BridgeTask struct {
	TaskID      string
	HostUID     uint32          // 该任务所属运行时的 host_uid；SO_PEERCRED 必须等于它
	Token       string          // 随机 token；沙箱内 token 文件 0600 属主 host_uid
	AllowedCaps map[string]bool // 桥权限 = 任务卡 allowedCaps（不是用户全部权限）；未列出即拒绝
}

// BridgeOptions 是桥服务配置。
type BridgeOptions struct {
	// SocketDir 是宿主侧 socket 目录；默认 /run/zeokeel（独立使用）。cmd/zeokeel 通过 platform 接线时使用
	// <UsersDir>/.bridge（容器 /run 可能只读；沙箱内路径仍固定为 /run/zeokeel/<task_id>.sock，由 init 注入）。
	SocketDir   string
	Handler     BridgeHandler // 平台能力调用适配器
	CallTimeout time.Duration // 单次能力调用超时；默认 30s
}

// BridgeMount 是注入一次沙箱执行的 zeokeel-call 桥信息（20.3.11）：由平台/调用方在 ExecRequest.Bridge 给出。
// init 在 pivot_root 后把宿主 socket bind 挂载为沙箱内 /run/zeokeel/<task_id>.sock（并建稳定符号链接
// /run/zeokeel/bridge.sock），把 token 写入 /run/zeokeel/token（0600，属主为映射后的 host_uid，即沙箱内 uid 0）。
// 上述挂载与文件都在沙箱 mntns 的 tmpfs 内，随执行结束销毁，不在宿主留下挂载残留。
type BridgeMount struct {
	// TaskID 是任务 ID（socket 文件名 /run/zeokeel/<task_id>.sock；只允许字母/数字/下划线/连字符，1-64 字符）。
	TaskID string
	// SocketHostPath 是宿主侧 unix socket 路径（由 Bridge.AddTask 创建；规范化绝对路径且为 socket 文件）。
	// 宿主目录须允许 host_uid 穿越（Bridge.AddTask 将 socket 目录设为 0711、socket 属主切到 host_uid 0600）。
	SocketHostPath string
	// Token 是随机 token（只经 initSpec 写入沙箱 /run/zeokeel/token，绝不进入用户命令环境变量/审计）。
	Token string
}

// bridgeRequest / bridgeResponse 是沙箱内 /usr/local/bin/zeokeel-call 与桥之间的单行 JSON 协议：
//
//	请求: {"token":"...","capability":"crm.customer.create","input":{...}}
//	成功: {"ok":true,"result":{...}}
//	失败: {"ok":false,"error":{"code":"forbidden","message":"..."}}
//
// 客户端读取到一行响应后关闭连接（每连接一次调用）。
type bridgeRequest struct {
	Token      string          `json:"token"`
	Capability string          `json:"capability"`
	Input      json.RawMessage `json:"input,omitempty"`
}

type bridgeErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type bridgeResponse struct {
	OK     bool             `json:"ok"`
	Result json.RawMessage  `json:"result,omitempty"`
	Error  *bridgeErrorBody `json:"error,omitempty"`
}

// Bridge 是 zeokeel-call 桥的 unix socket 服务端（20.3.11）：每任务一个专属 socket。
//
// 每次调用同时校验：① SO_PEERCRED 的 uid 等于任务的 host_uid；② token 与任务绑定值一致且任务未进入终态；
// ③ 能力在任务卡 allowedCaps 内。socket 与 token 在任务终态时销毁（RemoveTask）。
//
// 已接线：ExecRequest.Bridge 由 init bind 挂载 socket 到沙箱 /run/zeokeel/<task>.sock 并写 token 文件；
// 沙箱镜像内的 /usr/local/bin/zeokeel-call 客户端经 deploy/rootfs/build-call-client.sh 构建。
type Bridge struct {
	opts  BridgeOptions
	mu    sync.Mutex
	tasks map[string]*bridgeTask
}

type bridgeTask struct {
	binding BridgeTask
	ln      net.Listener
	sock    string
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	cmu     sync.Mutex
	conns   map[net.Conn]struct{}
}

// NewBridge 创建桥服务端（不启动任何监听；AddTask 时按任务监听）。
func NewBridge(opts BridgeOptions) *Bridge {
	if opts.SocketDir == "" {
		opts.SocketDir = "/run/zeokeel"
	}
	if opts.CallTimeout <= 0 {
		opts.CallTimeout = 30 * time.Second
	}
	return &Bridge{opts: opts, tasks: make(map[string]*bridgeTask)}
}

// AuthorizeBridgeCall 校验一次桥调用的认证与授权（纯函数，便于单测与审计）：
// ① SO_PEERCRED 的 uid 必须等于任务运行时的 host_uid；② token 必须与任务绑定值一致（常量时间比较）；
// ③ 任务必须未进入终态；④ capability 必须在任务卡 allowedCaps 内。
func AuthorizeBridgeCall(peerUID uint32, task BridgeTask, token, capability string, terminal bool) error {
	if terminal {
		return contract.Errorf(contract.CodeConflict, "任务已进入终态，桥已销毁")
	}
	if peerUID != task.HostUID {
		return contract.Errorf(contract.CodeForbidden, "SO_PEERCRED uid 与任务运行时的 host_uid 不匹配")
	}
	if task.Token == "" || token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(task.Token)) != 1 {
		return contract.Errorf(contract.CodeForbidden, "token 校验失败")
	}
	if capability == "" {
		return contract.Errorf(contract.CodeInvalidInput, "capability 不能为空")
	}
	if !task.AllowedCaps[capability] && !task.AllowedCaps[contract.AgentAllCaps] {
		return contract.Errorf(contract.CodeForbidden, "能力 %q 不在任务卡 allowedCaps 内", capability)
	}
	return nil
}

// AddTask 为任务创建专属 unix socket 并开始监听；返回 socket 路径（默认 /run/zeokeel/<task_id>.sock）。
// 任务终态时必须调用 RemoveTask 销毁 socket（与 token 文件）。
func (b *Bridge) AddTask(ctx context.Context, task BridgeTask) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := validatePathID("task", task.TaskID); err != nil {
		return "", err
	}
	// host_uid 由平台 uid 池分配（20.2.2 区间不含 0）；桥按 SO_PEERCRED 精确匹配该值。
	// 不在此额外拒绝 0：测试进程以 root 运行时对端 uid 为 0，需能验证绑定逻辑；生产若误传 0 也只允许 root 对端连接，
	// 不构成沙箱内非特权进程的越权面（沙箱 host_uid 均 ≥ 1）。
	if task.Token == "" {
		return "", fmt.Errorf("任务 %q 缺少 token", task.TaskID)
	}
	// 目录 0711：允许宿主 host_uid（沙箱 init 在 userns 内以映射 uid 运行）穿越到本任务 socket，但不可列目录；
	// 每个 socket 属主为对应任务的 host_uid、权限 0600，配合 SO_PEERCRED + token 做双因素认证（20.3.11）。
	if err := os.MkdirAll(b.opts.SocketDir, 0o711); err != nil {
		return "", fmt.Errorf("创建桥 socket 目录 %q 失败: %w", b.opts.SocketDir, err)
	}
	if err := os.Chmod(b.opts.SocketDir, 0o711); err != nil {
		return "", fmt.Errorf("设置桥 socket 目录权限 %q 失败: %w", b.opts.SocketDir, err)
	}
	sock := filepath.Join(b.opts.SocketDir, task.TaskID+".sock")
	if len(sock) > 100 { // unix sun_path 108 字节（含结尾 NUL），留余量
		return "", fmt.Errorf("桥 socket 路径过长（%d 字节，上限 100）：%q", len(sock), sock)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.tasks[task.TaskID]; exists {
		return "", contract.Errorf(contract.CodeConflict, "任务 %q 的桥已存在", task.TaskID)
	}
	// 清理上次崩溃遗留的旧 socket 文件（仅限 socket 目录内已校验路径）
	if fi, err := os.Lstat(sock); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return "", fmt.Errorf("桥 socket 路径 %q 已存在且不是 socket 文件", sock)
		}
		_ = os.Remove(sock)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return "", fmt.Errorf("监听桥 socket %q 失败: %w", sock, err)
	}
	// 仅任务运行时 uid（宿主非特权 uid，即沙箱内映射的 uid 0）与 root 可连接：0600 + 属主切到 host_uid:host_uid
	// （沙箱约定 host_gid==host_uid，userns 内 gid 0 映射 host_gid；属主/属组都匹配才不会有 overflow gid）。
	// 沙箱内进程以 userns 内 uid/gid 0 连接时，VFS 属主匹配才允许 connect；SO_PEERCRED 再按 host_uid 二次校验。
	// 非 root 测试进程无法把 socket chown 到其它 uid：此时保持当前属主，由 SO_PEERCRED 继续拒绝不匹配对端。
	if task.HostUID != uint32(os.Geteuid()) {
		if err := os.Chown(sock, int(task.HostUID), int(task.HostUID)); err != nil && os.Geteuid() == 0 {
			_ = ln.Close()
			_ = os.Remove(sock)
			return "", fmt.Errorf("设置桥 socket 属主为 host_uid %d 失败: %w", task.HostUID, err)
		}
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sock)
		return "", fmt.Errorf("设置桥 socket 权限失败: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	bt := &bridgeTask{
		binding: task,
		ln:      ln,
		sock:    sock,
		ctx:     ctx,
		cancel:  cancel,
		conns:   make(map[net.Conn]struct{}),
	}
	b.tasks[task.TaskID] = bt
	bt.wg.Add(1)
	run.Go(ctx, "bridge-accept-"+task.TaskID, func(ctx context.Context) error {
		defer bt.wg.Done()
		b.acceptLoop(bt)
		return nil
	}, run.LogError)
	return sock, nil
}

// RemoveTask 在任务进入终态时销毁桥：停止监听、关闭在途连接、等待处理退出、删除 socket（token 文件由调用方/沙箱销毁）。
// 幂等：任务不存在返回 nil。
func (b *Bridge) RemoveTask(ctx context.Context, taskID string) error {
	_ = ctx // 销毁必须完成（停止监听、等处理退出），不因调用方取消而半途放弃；保留参数以统一 I/O 函数签名
	b.mu.Lock()
	bt, ok := b.tasks[taskID]
	if ok {
		delete(b.tasks, taskID)
	}
	b.mu.Unlock()
	if !ok {
		return nil
	}
	bt.cancel()
	_ = bt.ln.Close()
	bt.cmu.Lock()
	for c := range bt.conns {
		_ = c.Close()
	}
	bt.cmu.Unlock()
	bt.wg.Wait()
	if err := os.Remove(bt.sock); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除桥 socket %q 失败: %w", bt.sock, err)
	}
	return nil
}

// Close 关闭全部任务的桥（服务停止/测试清理用）。
func (b *Bridge) Close() error {
	b.mu.Lock()
	ids := make([]string, 0, len(b.tasks))
	for id := range b.tasks {
		ids = append(ids, id)
	}
	b.mu.Unlock()
	var firstErr error
	for _, id := range ids {
		if err := b.RemoveTask(context.Background(), id); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (b *Bridge) acceptLoop(bt *bridgeTask) {
	for {
		conn, err := bt.ln.Accept()
		if err != nil {
			if bt.ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			// 瞬时错误：继续接受（避免一次 EMFILE 让整桥失效）
			continue
		}
		bt.cmu.Lock()
		bt.conns[conn] = struct{}{}
		bt.cmu.Unlock()
		bt.wg.Add(1)
		run.Go(bt.ctx, "bridge-conn-"+bt.binding.TaskID, func(ctx context.Context) error {
			defer bt.wg.Done()
			defer func() {
				bt.cmu.Lock()
				delete(bt.conns, conn)
				bt.cmu.Unlock()
				_ = conn.Close()
			}()
			b.handleConn(bt, conn)
			return nil
		}, run.LogError)
	}
}

// handleConn 处理一次调用：读取单行 JSON 请求 → SO_PEERCRED + token + 终态 + allowedCaps 校验 → handler → 单行响应。
func (b *Bridge) handleConn(bt *bridgeTask, conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(b.opts.CallTimeout))
	dec := json.NewDecoder(io.LimitReader(conn, 1<<20))
	var req bridgeRequest
	if err := dec.Decode(&req); err != nil {
		writeBridgeError(conn, contract.CodeInvalidInput, "桥请求 JSON 非法或超过 1MB")
		return
	}
	uid, err := peerUID(conn)
	if err != nil {
		writeBridgeError(conn, contract.CodeInternal, "无法读取 SO_PEERCRED")
		return
	}
	terminal := bt.ctx.Err() != nil
	if err := AuthorizeBridgeCall(uid, bt.binding, req.Token, req.Capability, terminal); err != nil {
		code, msg := bridgeErrCode(err)
		writeBridgeError(conn, code, msg)
		return
	}
	if b.opts.Handler == nil {
		writeBridgeError(conn, contract.CodeUnavailable, "桥未配置能力处理函数")
		return
	}
	callCtx, cancel := context.WithTimeout(bt.ctx, b.opts.CallTimeout)
	defer cancel()
	result, herr := b.opts.Handler(callCtx, bt.binding.TaskID, req.Capability, req.Input)
	if herr != nil {
		code, msg := bridgeErrCode(herr)
		writeBridgeError(conn, code, msg)
		return
	}
	resp := bridgeResponse{OK: true, Result: result}
	writeBridgeResponse(conn, resp)
}

// bridgeErrCode 把错误映射为对外错误码：contract.Error 透传其 code/message；普通错误统一 internal 且不泄露细节。
func bridgeErrCode(err error) (contract.Code, string) {
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce.Code, ce.Message
	}
	return contract.CodeInternal, "内部错误"
}

func writeBridgeError(conn net.Conn, code contract.Code, msg string) {
	writeBridgeResponse(conn, bridgeResponse{OK: false, Error: &bridgeErrorBody{Code: string(code), Message: msg}})
}

func writeBridgeResponse(conn net.Conn, resp bridgeResponse) {
	b, err := json.Marshal(resp)
	if err != nil {
		_, _ = conn.Write([]byte(`{"ok":false,"error":{"code":"internal","message":"响应编码失败"}}` + "\n"))
		return
	}
	_, _ = conn.Write(append(b, '\n'))
}

// peerUID 通过 SO_PEERCRED 读取对端进程的 uid（20.3.11 认证①）。
func peerUID(conn net.Conn) (uint32, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, fmt.Errorf("不是 unix socket 连接: %T", conn)
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) {
		cred, cerr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if cerr != nil {
		return 0, cerr
	}
	if cred == nil {
		return 0, fmt.Errorf("未取得 SO_PEERCRED")
	}
	return cred.Uid, nil
}

// bridgeTokenRe 约束桥 token 字符集与长度：允许 base64/base64url/hex 等常见随机 token 字符，拒绝空白/控制字符/NUL。
var bridgeTokenRe = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{1,256}$`)

// validateBridgeFields 校验桥挂载的结构字段（不访问文件系统；父进程 normalize 与 init 解码共用）。
func validateBridgeFields(b *BridgeMount) error {
	if b == nil {
		return nil
	}
	if err := validatePathID("task", b.TaskID); err != nil {
		return fmt.Errorf("bridge.taskId 非法: %w", err)
	}
	if len(b.TaskID)+len("/run/zeokeel/")+len(".sock") > 100 {
		return fmt.Errorf("bridge.taskId 过长：沙箱内 socket 路径需 ≤100 字节（当前 taskId=%d 字节）", len(b.TaskID))
	}
	if b.SocketHostPath == "" || strings.ContainsRune(b.SocketHostPath, 0) || !filepath.IsAbs(b.SocketHostPath) || filepath.Clean(b.SocketHostPath) != b.SocketHostPath {
		return fmt.Errorf("bridge.socketHostPath 必须为规范化的绝对路径，当前 %q", b.SocketHostPath)
	}
	if !bridgeTokenRe.MatchString(b.Token) {
		return fmt.Errorf("bridge.token 非法：应为 1-256 个 [A-Za-z0-9._~+/=-] 字符（不能为空/含空白或控制字符）")
	}
	return nil
}

// validateBridgeMount 校验桥挂载：结构字段 + 宿主 socket 存在且确为 socket 文件（父进程在创建命名空间前检查）。
func validateBridgeMount(b *BridgeMount) error {
	if b == nil {
		return nil
	}
	if err := validateBridgeFields(b); err != nil {
		return err
	}
	fi, err := os.Lstat(b.SocketHostPath)
	if err != nil {
		return fmt.Errorf("bridge.socketHostPath 不可用: %w", err)
	}
	if fi.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("bridge.socketHostPath 不是 unix socket 文件: %q", b.SocketHostPath)
	}
	return nil
}

// WriteTokenFileInUserNS 由沙箱 init 在 userns 内写 /run/zeokeel/token（20.3.11）：
// 沙箱内 uid 0 映射宿主 host_uid，因此 init 创建的普通文件在宿主侧属主自动为 host_uid；userns 只映射 0 一个 id，
// 不能 chown 到宿主数字 uid（会 EINVAL），故这里不做 chown，而是校验文件属主为命名空间内 0、权限 0600，再写入 token。
// 仅供 init 调用；宿主侧预写 token 文件用 WriteTokenFile。
func WriteTokenFileInUserNS(ctx context.Context, dir, name, token string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return fmt.Errorf("token 文件目录必须为规范化绝对路径，当前 %q", dir)
	}
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("token 文件名必须为单级文件名，当前 %q", name)
	}
	if token == "" {
		return fmt.Errorf("token 不能为空")
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return fmt.Errorf("token 文件目录 %q 不存在或不是目录", dir)
	}
	path, err := safeJoin(dir, name)
	if err != nil {
		return fmt.Errorf("token 文件路径非法: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("创建 token 文件 %q 失败: %w", path, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return fmt.Errorf("设置 token 文件权限失败: %w", err)
	}
	if _, err := f.WriteString(token); err != nil {
		_ = f.Close()
		return fmt.Errorf("写入 token 文件失败: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭 token 文件失败: %w", err)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("校验 token 文件失败: %w", err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		return fmt.Errorf("token 文件类型/权限异常: %v", fi.Mode())
	}
	// 沙箱内属主必须为 0（映射宿主 host_uid）；init 在 userns 内创建即满足，若异常则硬失败。
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Uid != 0 {
		return fmt.Errorf("token 文件属主应为命名空间内 0（宿主 host_uid），实际 uid=%d", st.Uid)
	}
	return nil
}

// WriteTokenFile 把任务桥 token 写入沙箱可见路径（规格 20.3.11：/run/zeokeel/token，0600，属主为该会话 host_uid）。
// 供宿主侧（测试/预写）使用；沙箱 init 在 userns 内写文件用 WriteTokenFileInUserNS。path 必须为规范化绝对路径。
func WriteTokenFile(ctx context.Context, dir, name, token string, hostUID, hostGID uint32) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return fmt.Errorf("token 文件目录必须为规范化绝对路径，当前 %q", dir)
	}
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, `/\\`) {
		return fmt.Errorf("token 文件名必须为单级文件名，当前 %q", name)
	}
	if token == "" {
		return fmt.Errorf("token 不能为空")
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return fmt.Errorf("token 文件目录 %q 不存在或不是目录", dir)
	}
	path, err := safeJoin(dir, name)
	if err != nil {
		return fmt.Errorf("token 文件路径非法: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("创建 token 文件 %q 失败: %w", path, err)
	}
	defer f.Close()
	if err := os.Chown(path, int(hostUID), int(hostGID)); err != nil {
		return fmt.Errorf("设置 token 文件属主失败: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("设置 token 文件权限失败: %w", err)
	}
	if _, err := f.WriteString(token); err != nil {
		return fmt.Errorf("写入 token 文件失败: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭 token 文件失败: %w", err)
	}
	return nil
}
