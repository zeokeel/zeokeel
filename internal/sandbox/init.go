package sandbox

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// InitEnvKey 是 re-exec init 模式的隐藏环境变量名。
//
// 父进程以 `exec.Command(自身可执行文件)` 重新执行同一二进制，并仅通过该环境变量传递 base64(JSON(initSpec))；
// 不新增任何 CLI 子命令或参数，`zeokeel` 的命令表与参数保持完全兼容。
//
// 本包在 init() 中识别该环境变量：只要进程导入了 internal/sandbox（例如 cmd/zeokeel 接线后），
// 以该环境变量启动的子进程会在 main 之前进入 init 模式并 os.Exit，无需修改 main。
// 必须在包 init 中进入（不提供从 main 显式调用的入口）：PR_SET_NO_NEW_PRIVS 与 capset 只作用于调用线程，
// 包 init 阶段运行时把主 goroutine 固定在主线程上，随后 execve 也在同一线程发生；这里再显式 LockOSThread 固化该前提，
// 避免将来改动让 execve 落到未降权的线程上（评审 #9）。
const InitEnvKey = initSpecEnv

// init 是隐藏的 init 模式自动钩子：正常进程中环境变量不存在，直接返回，不产生任何副作用；
// 仅当本进程由沙箱父进程以 InitEnvKey 重新执行时执行 init 流程。
func init() {
	if os.Getenv(initSpecEnv) == "" {
		return
	}
	goruntime.LockOSThread() // 降权（NO_NEW_PRIVS/capset/setresuid）与 execve 必须在同一线程，见上
	os.Exit(runInitChild())
}

// initError 携带 init 阶段与是否属于环境不支持，供状态行分类（ERR / UNSUPPORTED）。
type initError struct {
	Stage       string
	Unsupported bool
	Err         error
}

func (e *initError) Error() string { return fmt.Sprintf("%s: %v", e.Stage, e.Err) }

// Unwrap 返回底层错误。
func (e *initError) Unwrap() error { return e.Err }

func ifail(stage string, unsupported bool, format string, args ...any) error {
	return &initError{Stage: stage, Unsupported: unsupported, Err: fmt.Errorf(format, args...)}
}

// runInitChild 是 init 子进程入口：读取规格 → 等父进程放行（cgroup 就位后）→ 建命名空间内环境 →
// pivot_root/降权 → 报告 OK 并 exec 用户命令。任何失败经 fd 4 状态管道回报父进程后退出。
func runInitChild() int {
	raw := os.Getenv(initSpecEnv)
	spec, err := decodeInitSpec(raw)
	if err != nil {
		writeStatusLine(4, "ERR spec: "+sanitizeStatus(err.Error()))
		return 2
	}
	// 子进程不应继承父进程的信号处理；exec 前恢复默认（Go runtime 默认不捕获 SIGTERM 等；忽略 SIGHUP 等无必要）。
	syncByte, err := waitParentGo(spec.SyncFD)
	if err != nil {
		writeStatusLine(spec.StatusFD, "ERR sync: "+sanitizeStatus(err.Error()))
		return 1
	}
	warn := func(msg string) { writeStatusLine(spec.StatusFD, "WARN "+sanitizeStatus(msg)) }
	// 网络同步：父进程在放行前完成 veth/宿主侧/nft（或决定回退）。spec.Network 非空但父进程写的是回退字节时，
	// init 不配置 guest 网络（父进程已把回退告警并入执行结果）；仅 networkReady 才配置。
	if spec.Network != nil && syncByte != syncByteNetworkReady {
		spec.Network = nil
	}
	if err := setupSandbox(spec, warn); err != nil {
		kind := "ERR"
		stage := "init"
		var ie *initError
		if errors.As(err, &ie) {
			stage = ie.Stage
			if ie.Unsupported {
				kind = "UNSUPPORTED"
			}
		}
		writeStatusLine(spec.StatusFD, kind+" "+stage+": "+sanitizeStatus(err.Error()))
		return 1
	}
	if err := execUserCommand(spec); err != nil {
		// 注意：execUserCommand 在尝试 exec 前已写入 "OK"；此处追加 ERR 行，父进程会以 ERR 判定失败。
		writeStatusLine(spec.StatusFD, "ERR exec: "+sanitizeStatus(err.Error()))
		return 127
	}
	return 0
}

// sync 协议字节（父进程在 cgroup 迁入/网络接线完成后向 fd 3 写 1 字节放行 init）：
//   - syncByteReady：无网络接入（或未请求网络），init 直接继续；
//   - syncByteNetworkReady：父进程已完成 veth/宿主侧/nft 接线，init 需用 netlink 配置 guest 网络；
//   - syncByteNetworkFallback：请求了网络但父进程接线失败（无权限/缺工具等），已回退环回模式；init 跳过 guest 配置。
const (
	syncByteReady           byte = '1'
	syncByteNetworkReady    byte = 'N'
	syncByteNetworkFallback byte = 'F'
)

// waitParentGo 阻塞等待父进程在 cgroup 迁入/网络接线完成后写入的 1 字节放行信号（fd 3），返回同步字节。
func waitParentGo(fd int) (byte, error) {
	if fd != 3 {
		return 0, fmt.Errorf("sync fd 约定为 3，实际 %d", fd)
	}
	var b [1]byte
	for {
		n, err := unix.Read(fd, b[:])
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			_ = unix.Close(fd)
			return 0, fmt.Errorf("读取父进程放行信号失败: %w", err)
		}
		if n == 0 {
			_ = unix.Close(fd)
			return 0, fmt.Errorf("父进程在放行前关闭了启动管道（cgroup 迁入失败或启动被取消）")
		}
		_ = unix.Close(fd)
		return b[0], nil
	}
}

// setupSandbox 在已创建的 userns/mntns/pidns/uts/ipc/net 命名空间内完成隔离环境构建：
// 校验映射 → rprivate/rslave → overlay lower+upper → /proc 与 /proc/sys 收紧 → /sys 只读 →
// /dev、/tmp、/run、workspace bind → pivot_root → 卸载旧根 → chdir 工作目录 → NoNewPrivs+清空能力。
func setupSandbox(spec initSpec, warn func(string)) error {
	if err := verifyIdentity(spec); err != nil {
		return ifail("identity", false, "%v", err)
	}
	// 新 netns 初始只有 lo 且为 down；出网后续经 veth+代理接入，先把 lo 拉起（127.0.0.1 可用）。
	if err := enableLoopback(); err != nil {
		return ifail("loopback", isMountUnsupported(err), "启用 lo 失败: %v", err)
	}
	// 默认 Exec 网络接入（C 项）：父进程已在放行前创建 veth 并把 guest 对端移入本 netns；这里用纯 Go netlink
	// 配置 guest 地址/默认路由（不依赖 rootfs 内 ip/nsenter；需 userns 内 CAP_NET_ADMIN，降权前执行）。
	if spec.Network != nil {
		if err := configureGuestNetwork(spec.Network); err != nil {
			return ifail("network", false, "配置沙箱 guest 网络失败: %v", err)
		}
	}
	if err := unix.Sethostname([]byte(spec.Hostname)); err != nil {
		return ifail("uts", false, "设置主机名失败: %v", err)
	}
	// 顺序要点（20.2.2）：先 rprivate 阻断传播，再 rslave 保证宿主后续挂载仍可见；
	// 缺 rslave 时容器与宿主共享根传播会导致 overlay/bind 不可见。
	// 传播阻断失败必须硬失败：不允许在挂载传播未被阻断的 mntns 里继续（16.7 要求）。
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return ifail("mount-private", false, "make-rprivate / 失败: %v", err)
	}
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_SLAVE, ""); err != nil {
		return ifail("mount-slave", false, "make-rslave / 失败: %v", err)
	}
	if err := mountOverlay(spec); err != nil {
		return err
	}
	// 新根内挂载点（写入 overlay upper，属主为映射后的 host_uid）
	root := spec.RootMountDir
	for _, rel := range []string{"proc", "sys", "dev", "dev/pts", "dev/shm", "tmp", "run", "run/zeokeel", "mnt", "mnt/workspace", ".old"} {
		if err := os.MkdirAll(filepath.Join(root, rel), 0o755); err != nil {
			return ifail("mkdir", false, "创建新根挂载点 /%s 失败: %v", rel, err)
		}
	}
	if err := mountProc(root); err != nil {
		return err
	}
	if err := mountSysfs(spec); err != nil {
		return err
	}
	if err := setupDev(spec, warn); err != nil {
		return err
	}
	if err := setupTmpAndRun(spec); err != nil {
		return err
	}
	// 资源视图（ADR-268）：/proc 与 /sys 已挂好、/run tmpfs 已就绪；覆盖 meminfo/cpuinfo/stat/cpu 列表并设置亲和性。
	applyResourceView(spec.RootMountDir, spec.View, warn)
	if err := bindWorkspace(spec); err != nil {
		return err
	}
	if err := bindReadOnlyMounts(spec); err != nil {
		return err
	}
	// 桥：pivot 前暂存宿主 socket 挂载（源路径在旧根）；pivot 后 bind 到 /run/zeokeel/<task>.sock 并写 token。
	if err := bindBridgeSource(spec); err != nil {
		return err
	}
	if err := pivotNewRoot(spec); err != nil {
		return err
	}
	if err := injectBridge(spec, warn); err != nil {
		return err
	}
	// HOME（默认在工作区内，ADR-226）不存在时自动创建：pivot 之后以沙箱 root（宿主 host_uid）身份创建，
	// 路径解析在沙箱内完成，不会经工作区里的符号链接触及宿主；失败只告警，不阻断命令。
	if home := homeDirFromEnv(spec.Env); home != "" {
		if err := os.MkdirAll(home, 0o700); err != nil {
			warn(fmt.Sprintf("创建 HOME 目录 %s 失败（语言级安装可能无法持久）: %v", home, err))
		}
	}
	if err := unix.Chdir(spec.WorkDir); err != nil {
		return ifail("chdir", false, "切换工作目录 %q 失败: %v", spec.WorkDir, err)
	}
	if err := dropPrivileges(); err != nil {
		return ifail("drop-privileges", false, "%v", err)
	}
	return nil
}

// verifyIdentity 校验 userns 内身份为 0 且 uid_map/gid_map 恰为 0 → host_uid/host_gid（映射为单个 id）。
// 这是"容器内 0 映射到宿主非特权 uid"（20.2.2、16.7）的运行时自检，防止映射配置被绕过。
func verifyIdentity(spec initSpec) error {
	if unix.Getuid() != 0 || unix.Geteuid() != 0 || unix.Getgid() != 0 || unix.Getegid() != 0 {
		return fmt.Errorf("userns 内身份不是 0: uid=%d euid=%d gid=%d egid=%d", unix.Getuid(), unix.Geteuid(), unix.Getgid(), unix.Getegid())
	}
	if err := verifyIDMap("/proc/self/uid_map", spec.HostUID); err != nil {
		return fmt.Errorf("uid_map 校验失败: %w", err)
	}
	if err := verifyIDMap("/proc/self/gid_map", spec.HostGID); err != nil {
		return fmt.Errorf("gid_map 校验失败: %w", err)
	}
	return nil
}

func verifyIDMap(path string, hostID uint32) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("读取 %s 失败: %w", path, err)
	}
	fields := strings.Fields(string(b))
	if len(fields) != 3 {
		return fmt.Errorf("%s 映射格式异常: %q", path, strings.TrimSpace(string(b)))
	}
	want := strconv.FormatUint(uint64(hostID), 10)
	if fields[0] != "0" || fields[1] != want || fields[2] != "1" {
		return fmt.Errorf("%s 期望 \"0 %s 1\"，实际 %q", path, want, strings.TrimSpace(string(b)))
	}
	return nil
}

// execUserCommand 解析命令路径、清理 fd、写入 OK 状态并 exec 用户命令（替换 init 进程本身）。
// 成功时不返回；失败返回错误（状态 fd 仍打开，调用方追加 ERR 行）。
func execUserCommand(spec initSpec) error {
	path, err := lookPathInEnv(spec.Command[0], spec.Env)
	if err != nil {
		return err
	}
	if err := closeOtherFDs(spec.StatusFD); err != nil {
		return fmt.Errorf("清理额外 fd 失败: %w", err)
	}
	unix.CloseOnExec(spec.StatusFD)
	if err := writeAllFD(spec.StatusFD, []byte("OK\n")); err != nil {
		return fmt.Errorf("写就绪状态失败: %w", err)
	}
	if err := unix.Exec(path, spec.Command, spec.Env); err != nil {
		return fmt.Errorf("exec %q 失败: %w", path, err)
	}
	return nil
}

// lookPathInEnv 在沙箱内按 PATH 解析裸命令名；含 "/" 的命令在父进程已校验为规范化绝对路径。
// 自行实现而非 os/exec.LookPath：必须使用传给用户命令的 env（而非 init 进程 env），且只接受绝对 PATH 目录。
func lookPathInEnv(name string, env []string) (string, error) {
	if strings.Contains(name, "/") {
		if !strings.HasPrefix(name, "/") {
			return "", fmt.Errorf("命令 %q 含路径时必须为绝对路径", name)
		}
		return name, nil
	}
	var pathVal string
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == "PATH" {
			pathVal = v
		}
	}
	for _, dir := range filepath.SplitList(pathVal) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		cand := filepath.Join(dir, name)
		fi, err := os.Stat(cand)
		if err != nil || fi.IsDir() {
			continue
		}
		if fi.Mode().Perm()&0o111 != 0 {
			return cand, nil
		}
	}
	return "", fmt.Errorf("在 PATH 中找不到可执行命令 %q（PATH=%q）", name, pathVal)
}

// closeOtherFDs 清理 init 进程从父进程继承的额外 fd，保证 exec 后用户命令只看到 0/1/2。
//
// 只逐个关闭 3..keep-1（即同步管道 fd 3；状态管道 keep 设 CLOEXEC 由 exec 自动关闭）。
// 不遍历关闭 keep 之后的 fd：Go runtime 自己的 epoll 等 fd 均为 CLOEXEC，exec 时内核自动关闭；
// 在 Go 进程里手动 close 它们会与 sysmon/netpoll 线程竞争（epollwait EBADF → fatal error: netpoll failed）。
// 父进程（os/exec）传给子进程的 fd 只有 0/1/2 与 ExtraFiles（3、4），其余父进程 fd 均为 CLOEXEC。
func closeOtherFDs(keep int) error {
	for fd := 3; fd < keep; fd++ {
		if err := unix.Close(fd); err != nil && !errors.Is(err, unix.EBADF) {
			return fmt.Errorf("关闭继承的 fd %d 失败: %w", fd, err)
		}
	}
	unix.CloseOnExec(keep)
	return nil
}

// sanitizeStatus 清理状态行中的换行与超长内容，避免污染父进程状态协议。
func sanitizeStatus(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 3000 {
		s = s[:3000] + "…"
	}
	return s
}

func writeStatusLine(fd int, line string) {
	_ = writeAllFD(fd, []byte(line+"\n"))
}

func writeAllFD(fd int, b []byte) error {
	for len(b) > 0 {
		n, err := unix.Write(fd, b)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}

// 确保信号包被引用（init 子进程在 exec 前不安装额外信号处理；保留默认处置）。
var _ = signal.Ignore
