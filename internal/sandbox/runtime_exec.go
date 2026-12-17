package sandbox

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/zeokeel/zeokeel/internal/run"
	"golang.org/x/sys/unix"
)

// Exec 在一次性隔离沙箱中执行命令（20.2.2 执行链）：真实 userns + overlay lower/upper + workspace bind +
// pivot_root + 伪文件系统收紧 + cgroup 限额 + 输出采集 + 超时/取消杀进程组 + 全量清理。
func (m *Manager) Exec(ctx context.Context, req ExecRequest) (res *ExecResult, err error) {
	if !m.cfg.Enabled {
		return nil, &UnsupportedError{Reason: "runtime.enabled=false，用户隔离运行时已禁用（20.2.5 显式降级）"}
	}
	if runtime.GOOS != "linux" {
		return nil, &UnsupportedError{Reason: "仅支持 Linux 宿主（20.2.5）"}
	}
	if os.Geteuid() != 0 {
		return nil, &UnsupportedError{Reason: "沙箱运行时要求进程以 root 启动（15.3.3）"}
	}
	req, err = m.normalizeExecRequest(req)
	if err != nil {
		return nil, err
	}
	if cerr := ctx.Err(); cerr != nil {
		now := time.Now()
		return &ExecResult{ExitCode: -1, Canceled: true, StartedAt: now, EndedAt: now}, fmt.Errorf("%w: %w", ErrCanceled, cerr)
	}
	paths, err := m.validateSession(req.Session)
	if err != nil {
		return nil, err
	}
	release, err := m.locks.lock(ctx, lockKey(req.UserID, req.RuntimeID))
	if err != nil {
		now := time.Now()
		return &ExecResult{ExitCode: -1, Canceled: true, StartedAt: now, EndedAt: now}, fmt.Errorf("%w: %w", ErrCanceled, err)
	}

	// 1) 会话目录/属主（20.2.2）
	if err := m.prepareLocked(ctx, paths, req.Session); err != nil {
		release()
		return nil, err
	}
	if req.Concurrent {
		// 长驻进程通道：目录准备好即放锁，登记为在运行的常驻进程（DestroySession 等它退出）。
		defer m.procs.enter(lockKey(req.UserID, req.RuntimeID))()
		release()
	} else {
		defer release()
	}
	m.disks.markActive(req.UserID, 1)
	defer m.disks.markActive(req.UserID, -1)
	defer func() {
		if res != nil {
			res.Warnings = append(res.Warnings, m.disks.takeNotices(req.UserID)...)
		}
	}()
	// 2) 执行级目录：overlay 挂载点与 workdir 按执行隔离（upper 为会话级共享）
	execID := m.nextExecID()
	m.markExecActive(execID, true)
	defer m.markExecActive(execID, false)
	execDir := filepath.Join(paths.SessionDir, "exec-"+execID)
	rootDir, workDir, err := paths.ExecDirs(execID)
	if err != nil {
		return nil, err
	}
	// 长驻进程（Concurrent）不持会话锁，与其他执行同时挂载 overlay；overlayfs 不允许多个挂载共用同一 upper
	// （内核拒绝或行为未定义），所以长驻进程用执行级私有 upper：它对根文件系统的改动随进程结束丢弃，
	// 需要持久的数据写在 workspace（命令型 MCP 的安装目录与 HOME 都在 workspace，ADR-414）。
	upperDir := paths.UpperDir
	dirs := []string{execDir, rootDir, workDir}
	if req.Concurrent {
		upperDir = filepath.Join(execDir, "upper")
		dirs = append(dirs, upperDir)
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("创建执行目录 %q 失败: %w", d, err)
		}
		if err := os.Lchown(d, int(req.HostUID), int(req.HostGID)); err != nil {
			return nil, fmt.Errorf("设置执行目录 %q 属主失败: %w", d, err)
		}
	}
	if req.Concurrent {
		// 私有 upper 同样要预建 lower 的目录骨架（与 prepareLocked 对会话 upper 的处理一致）：否则真实镜像里宿主 root
		// 属主的 /dev、/run 等目录在沙箱内不可写，init 建 /dev/pts 等挂载点失败，长驻进程一律起不来。
		if err := mirrorRootfsDirs(paths.RootfsDir, upperDir, req.HostUID, req.HostGID); err != nil {
			return nil, err
		}
	}

	// 清理（defer 统一执行）：cgroup、暂存挂载、执行目录。任何一步失败都不影响已返回结果，仅记入 Warnings。
	clean := &execCleanup{execDir: execDir}
	defer func() {
		warns := clean.run()
		if res != nil {
			res.Warnings = append(res.Warnings, warns...)
		} else if err != nil && len(warns) > 0 {
			err = fmt.Errorf("%w（清理告警：%s）", err, strings.Join(warns, "；"))
		}
	}()

	// 3) cgroup v2（可显式降级）：先建目录与限额；子进程启动后立即迁入，再放行 init。
	if !m.cfg.DisableCgroup {
		cg, cerr := m.prepareCgroup(execID, req.Limits)
		if cerr != nil {
			return nil, cerr
		}
		clean.cg = cg
	}

	// 4) 父进程暂存 proc/sysfs 挂载点：本容器 /proc 含锁定子挂载（Docker 默认 mask/readonly），
	//    内核 mount_too_revealing 会拒绝在 userns 中新挂 proc/sysfs；在父进程（init userns 拥有 mntns）
	//    挂一份可见的 proc/sysfs，子进程 clone 时复制挂载表，随后即可在 userns 中挂自己的 proc/sysfs。
	//    clone 完成后（Start 返回）立即在父进程卸载暂存挂载，父进程 mountinfo 不留残留。
	clean.stageProc = filepath.Join(m.cfg.StagingDir, "exec-"+execID, "proc")
	clean.stageSys = filepath.Join(m.cfg.StagingDir, "exec-"+execID, "sys")
	if err := os.MkdirAll(clean.stageProc, 0o700); err != nil {
		return nil, &SetupError{Stage: "staging", Err: fmt.Errorf("创建暂存挂载点失败: %w", err)}
	}
	if err := os.MkdirAll(clean.stageSys, 0o700); err != nil {
		return nil, &SetupError{Stage: "staging", Err: fmt.Errorf("创建暂存挂载点失败: %w", err)}
	}
	if err := unix.Mount("proc", clean.stageProc, "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return nil, &UnsupportedError{Reason: fmt.Sprintf("父进程无法暂存 proc 挂载点（%v）；需在容器挂载命名空间具有 CAP_SYS_ADMIN 且 /proc 可挂载", err)}
	}
	clean.stageProcMounted = true
	if err := unix.Mount("sysfs", clean.stageSys, "sysfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return nil, &UnsupportedError{Reason: fmt.Sprintf("父进程无法暂存 sysfs 挂载点（%v）", err)}
	}
	clean.stageSysMounted = true

	// 5) 输出采集：head/tail 始终采集；OutputDir 非空时完整输出落盘（打开失败降级为 Warnings）。
	stdoutCap, _ := newOutputCapture(OutputHeadBytes, OutputTailBytes, "")
	stderrCap, _ := newOutputCapture(OutputHeadBytes, OutputTailBytes, "")
	if req.OutputDir != "" {
		if err := os.MkdirAll(req.OutputDir, 0o700); err != nil {
			return nil, fmt.Errorf("创建输出目录 %q 失败: %w", req.OutputDir, err)
		}
		if c, cerr := newOutputCapture(OutputHeadBytes, OutputTailBytes, filepath.Join(req.OutputDir, "stdout")); cerr == nil {
			stdoutCap = c
		}
		if c, cerr := newOutputCapture(OutputHeadBytes, OutputTailBytes, filepath.Join(req.OutputDir, "stderr")); cerr == nil {
			stderrCap = c
		}
	}
	defer func() {
		_ = stdoutCap.Close()
		_ = stderrCap.Close()
	}()

	// 6) init 规格与启动：re-exec 当前可执行文件；命名空间在 clone 时一次创建，uid/gid 映射由 Go 运行时写入，
	//    子进程在 userns 内以 uid 0（宿主 host_uid）与完整 userns 能力运行，挂载完成后清空能力再 exec。
	exe, err := m.initExecutable()
	if err != nil {
		return nil, &SetupError{Stage: "start", Err: err}
	}
	tmpfsMB := req.Limits.MemoryMB
	if tmpfsMB < 16 {
		tmpfsMB = 16
	}
	if tmpfsMB > 2048 {
		tmpfsMB = 2048
	}
	spec := initSpec{
		Version:      1,
		RootfsDir:    paths.RootfsDir,
		WorkspaceDir: paths.WorkspaceDir,
		UpperDir:     upperDir,
		WorkDirHost:  workDir,
		RootMountDir: rootDir,
		Command:      req.Command,
		Env:          buildEnv(req.Env),
		WorkDir:      req.WorkDir,
		Hostname:     req.Hostname,
		TmpfsMB:      tmpfsMB,
		MountSysfs:   true,
		HostUID:      req.HostUID,
		HostGID:      req.HostGID,
		SyncFD:       3,
		StatusFD:     4,
		Bridge:       initBridgeOf(req.Bridge),
		Network:      req.Network,
		ReadOnly:     req.ReadOnlyMounts,
		View:         buildResourceView(req.Limits, clean.cg.memoryCurrent()),
	}
	// 动态内存视图（ADR-297）：有 cgroup 时 /proc/meminfo 由父进程在宿主侧（本次暂存目录）生成并每秒刷新，init 按路径只读 bind。
	var memView *liveMeminfo
	if clean.cg != nil && spec.View != nil && spec.View.MemTotalBytes > 0 {
		if lm, lerr := newLiveMeminfo(filepath.Dir(clean.stageProc), spec.View.MemTotalBytes, clean.cg); lerr == nil {
			memView = lm
			defer memView.close()
			spec.View.MeminfoPath = lm.path
		}
	}
	specB64, err := encodeInitSpec(spec)
	if err != nil {
		return nil, &SetupError{Stage: "spec", Err: err}
	}

	syncR, syncW, err := os.Pipe()
	if err != nil {
		return nil, &SetupError{Stage: "pipe", Err: err}
	}
	statusR, statusW, err := os.Pipe()
	if err != nil {
		_ = syncR.Close()
		_ = syncW.Close()
		return nil, &SetupError{Stage: "pipe", Err: err}
	}
	// 父进程持有的管道端在 Exec 返回时关闭（child 端已由 exec.Cmd dup 到 fd 3/4）
	defer func() {
		_ = syncR.Close()
		_ = syncW.Close()
		_ = statusR.Close()
		_ = statusW.Close()
	}()

	cmd := exec.Command(exe)
	cmd.Env = []string{initSpecEnv + "=" + specB64, "PATH=/usr/bin:/bin"}
	cmd.Stdin = nil
	if req.Stdin != nil {
		cmd.Stdin = req.Stdin
	}
	cmd.Stdout = stdoutCap
	if req.StdoutTee != nil {
		cmd.Stdout = io.MultiWriter(stdoutCap, req.StdoutTee)
	}
	cmd.Stderr = stderrCap
	if req.StderrTee != nil {
		cmd.Stderr = io.MultiWriter(stderrCap, req.StderrTee)
	}
	cmd.ExtraFiles = []*os.File{syncR, statusW}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:                 unix.CLONE_NEWUSER | unix.CLONE_NEWNS | unix.CLONE_NEWPID | unix.CLONE_NEWUTS | unix.CLONE_NEWIPC | unix.CLONE_NEWNET,
		UidMappings:                []syscall.SysProcIDMap{{ContainerID: 0, HostID: int(req.HostUID), Size: 1}},
		GidMappings:                []syscall.SysProcIDMap{{ContainerID: 0, HostID: int(req.HostGID), Size: 1}},
		GidMappingsEnableSetgroups: true, // 允许子进程清空从父进程继承的附加组，避免携带宿主 root 组
		Credential:                 &syscall.Credential{Uid: 0, Gid: 0},
		Setpgid:                    true, // 进程组首进程=init PID，超时/取消时 kill(-pgid) 杀整个进程组
		Pdeathsig:                  syscall.SIGKILL,
	}
	if err := cmd.Start(); err != nil {
		if isUnsupportedStartError(err) {
			return nil, &UnsupportedError{Reason: fmt.Sprintf("无法创建沙箱命名空间/启动 init（user namespace 或权限受限？）: %v", err)}
		}
		return nil, &SetupError{Stage: "start", Err: err}
	}
	pid := cmd.Process.Pid
	if memView != nil {
		stopMemView := memView.start(time.Second)
		defer stopMemView()
	}
	// 父进程侧关闭已交给子进程的管道端（子进程持有 fd 3/4 副本）；syncR/statusW 的 defer 会重复 Close（忽略错误）。
	_ = syncR.Close()
	_ = statusW.Close()

	// 回收 goroutine：cmd.Wait 释放进程并等待 stdout/stderr 复制完成；结果经 channel 返回，避免裸 go func。
	type waitResult struct{ err error }
	waitCh := make(chan error, 1)
	run.Go(context.Background(), "sandbox-wait", func(_ context.Context) error {
		waitCh <- cmd.Wait()
		return nil
	}, nil)

	// 状态读取 goroutine：读到 EOF 为止（init exec 成功时 status fd 带 CLOEXEC 自动关闭；失败时 init 写完 ERR 后退出）。
	type statusResult struct {
		lines []string
		err   error
	}
	statusCh := make(chan statusResult, 1)
	run.Go(context.Background(), "sandbox-status", func(_ context.Context) error {
		sc := bufio.NewScanner(statusR)
		sc.Buffer(make([]byte, 0, 4096), 1<<20)
		var lines []string
		for sc.Scan() {
			lines = append(lines, sc.Text())
		}
		statusCh <- statusResult{lines: lines, err: sc.Err()}
		return nil
	}, nil)

	// 7) cgroup：先迁入 init 进程，再放行（cgroup 委派提前）；然后父进程卸载暂存挂载（clone 已完成，子进程 mntns 已有副本）。
	if clean.cg != nil {
		if err := clean.cg.AddPID(ctx, pid); err != nil {
			killSandboxProcess(pid, clean.cg)
			werr := waitForWait(waitCh, 10*time.Second)
			if werr != nil {
				err = fmt.Errorf("%w（且等待子进程退出失败：%v）", err, werr)
			}
			return nil, &SetupError{Stage: "cgroup", Unsupported: true, Err: err}
		}
	}
	_ = unmountStage(&clean.stageProcMounted, clean.stageProc)
	_ = unmountStage(&clean.stageSysMounted, clean.stageSys)

	// 7.5) 强制出网网络接入（C 项，task-20）：在放行 init 之前完成 veth/宿主侧/nft 与 guest 对端移入；
	// init 收到 networkReady 同步字节后用 netlink 配置 guest 地址/默认路由。任一步失败（无权限/缺工具/内核拒绝）
	// 均回退环回代理模式并告警（不阻断命令执行）；回退时 init 不配置 guest 网络，且本沙箱不具备强制重定向。
	var netWarnings []string
	networkReady := false
	if req.Network != nil {
		if nerr := SetupHostNetwork(ctx, &ExecNetRunner{}, req.Network, pid); nerr != nil {
			netWarnings = append(netWarnings, "强制出网网络接入不可用，已回退环回代理模式（未强制重定向）："+truncateForError(nerr.Error(), 300))
		} else {
			networkReady = true
			clean.network = req.Network
		}
	}
	syncByte := syncByteReady
	if req.Network != nil {
		if networkReady {
			syncByte = syncByteNetworkReady
		} else {
			syncByte = syncByteNetworkFallback
		}
	}
	if _, werr := syncW.Write([]byte{syncByte}); werr != nil {
		// 子进程可能已提前退出；继续走状态/等待路径以取得具体错误
	}
	_ = syncW.Close()

	// 8) 等待 init 就绪（setup 阶段）：状态管道 EOF 表示 exec 成功或 init 失败退出；受 SetupTimeout 与 ctx 约束。
	setupTimer := time.NewTimer(SetupTimeout)
	var st statusResult
	select {
	case st = <-statusCh:
		if !setupTimer.Stop() {
			select {
			case <-setupTimer.C:
			default:
			}
		}
	case <-ctx.Done():
		setupTimer.Stop()
		killSandboxProcess(pid, clean.cg)
		_ = waitForWait(waitCh, 10*time.Second)
		now := time.Now()
		return &ExecResult{ExitCode: -1, Canceled: true, StartedAt: now, EndedAt: now}, fmt.Errorf("%w: %w", ErrCanceled, ctx.Err())
	case <-setupTimer.C:
		killSandboxProcess(pid, clean.cg)
		_ = waitForWait(waitCh, 10*time.Second)
		return nil, &TimeoutError{Timeout: SetupTimeout, Phase: "setup"}
	}

	okSeen := false
	var setupErr error
	warnings := append([]string(nil), netWarnings...)
	for _, line := range st.lines {
		switch {
		case line == "OK":
			okSeen = true
		case strings.HasPrefix(line, "WARN "):
			warnings = append(warnings, strings.TrimPrefix(line, "WARN "))
		case strings.HasPrefix(line, "ERR "):
			setupErr = parseInitStatusLine(line, false)
		case strings.HasPrefix(line, "UNSUPPORTED "):
			setupErr = parseInitStatusLine(line, true)
		}
	}
	if setupErr != nil || !okSeen {
		killSandboxProcess(pid, clean.cg)
		_ = waitForWait(waitCh, 10*time.Second)
		if setupErr == nil {
			detail := ""
			if st.err != nil {
				detail = st.err.Error()
			}
			stderrHint := strings.TrimSpace(string(stderrCap.snapshot().Head))
			if stderrHint != "" {
				detail += fmt.Sprintf("；init stderr: %s", truncateForError(stderrHint, 512))
			}
			setupErr = &SetupError{Stage: "init", Err: fmt.Errorf("init 未返回就绪状态（可能提前退出；%s）", detail)}
		}
		return nil, setupErr
	}
	startedAt := time.Now()

	// 9) 命令执行阶段：等待退出 / 超时 / 取消；超时或取消时 kill 整个进程组（kill(-pgid)）+ PID 1（pidns init）+ cgroup.kill。
	runTimer := time.NewTimer(req.Timeout)
	var waitErr error
	timedOut, canceled := false, false
	select {
	case waitErr = <-waitCh:
		if !runTimer.Stop() {
			select {
			case <-runTimer.C:
			default:
			}
		}
	case <-runTimer.C:
		timedOut = true
		killSandboxProcess(pid, clean.cg)
		waitErr = waitForWait(waitCh, 10*time.Second)
	case <-ctx.Done():
		canceled = true
		if !runTimer.Stop() {
			select {
			case <-runTimer.C:
			default:
			}
		}
		killSandboxProcess(pid, clean.cg)
		waitErr = waitForWait(waitCh, 10*time.Second)
	}
	// 兜底：再杀一次进程组/cgroup，保证命令派生后脱离进程组的子进程与 pidns 内全部进程被清理（PID 1 退出时内核也会杀整个 pidns）。
	killSandboxProcess(pid, clean.cg)

	// 10) 汇总结果
	ps := cmd.ProcessState
	exitCode := -1
	if ps != nil {
		if ws, ok := ps.Sys().(syscall.WaitStatus); ok {
			switch {
			case ws.Exited():
				exitCode = ws.ExitStatus()
			case ws.Signaled():
				exitCode = 128 + int(ws.Signal())
			}
		} else if ps.Exited() {
			exitCode = ps.ExitCode()
		}
	}
	_ = stdoutCap.Close()
	_ = stderrCap.Close()
	so := stdoutCap.snapshot()
	se := stderrCap.snapshot()
	endedAt := time.Now()
	res = &ExecResult{
		ExitCode:    exitCode,
		TimedOut:    timedOut,
		Canceled:    canceled,
		StartedAt:   startedAt,
		EndedAt:     endedAt,
		Duration:    endedAt.Sub(startedAt),
		StdoutHead:  so.Head,
		StdoutTail:  so.Tail,
		StderrHead:  se.Head,
		StderrTail:  se.Tail,
		StdoutBytes: so.Total,
		StderrBytes: se.Total,
		StdoutFile:  so.FilePath,
		StderrFile:  se.FilePath,
		Warnings:    warnings,
	}
	if so.FileErr != "" {
		res.Warnings = append(res.Warnings, so.FileErr)
	}
	if se.FileErr != "" {
		res.Warnings = append(res.Warnings, se.FileErr)
	}
	if waitErr != nil && !errors.Is(waitErr, ErrWaitTimeout) {
		var ee *exec.ExitError
		if !errors.As(waitErr, &ee) {
			res.Warnings = append(res.Warnings, fmt.Sprintf("等待进程退出返回异常: %v", waitErr))
		}
	}
	if errors.Is(waitErr, ErrWaitTimeout) {
		return res, fmt.Errorf("%w: %w", ErrWaitTimeout, waitErr)
	}
	if canceled {
		cerr := ctx.Err()
		if cerr == nil {
			cerr = context.Canceled
		}
		return res, fmt.Errorf("%w: %w", ErrCanceled, cerr)
	}
	if timedOut {
		return res, &TimeoutError{Timeout: req.Timeout, Phase: "run"}
	}
	return res, nil
}

// execCleanup 汇总一次执行需要回收的资源：cgroup、父进程暂存挂载与目录、执行级 overlay 挂载点/workdir。
type execCleanup struct {
	execDir          string
	cg               *cgroup
	stageProc        string
	stageSys         string
	stageProcMounted bool
	stageSysMounted  bool
	// network 是本次执行已成功接入的强制出网规划（veth/nft）；清理时 teardown（幂等；忽略已不存在错误）。
	network *NetPlan
}

// run 执行清理并返回非致命告警（幂等：可多次调用）。
func (c *execCleanup) run() []string {
	var warns []string
	if err := unmountStage(&c.stageProcMounted, c.stageProc); err != nil {
		warns = append(warns, fmt.Sprintf("卸载暂存 proc 挂载点失败: %v", err))
	}
	if err := unmountStage(&c.stageSysMounted, c.stageSys); err != nil {
		warns = append(warns, fmt.Sprintf("卸载暂存 sysfs 挂载点失败: %v", err))
	}
	if c.stageProc != "" {
		if err := os.RemoveAll(filepath.Dir(c.stageProc)); err != nil {
			warns = append(warns, fmt.Sprintf("清理暂存目录失败: %v", err))
		}
	}
	if c.cg != nil {
		// 进程已退出/已杀；再杀一次并删除 cgroup（cgroup2 只能 rmdir，Remove 内含重试）
		cctx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = c.cg.Kill(cctx)
		err := c.cg.Remove(cctx)
		ccancel()
		if err != nil {
			warns = append(warns, fmt.Sprintf("清理 cgroup 失败: %v", err))
		}
		c.cg = nil
	}
	if c.network != nil {
		// 沙箱 netns 已随进程退出销毁（对端 veth 被内核连带删除）；删除 nft 表并兜底删宿主 veth（忽略已不存在）。
		tctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := TeardownHostNetwork(tctx, &ExecNetRunner{}, c.network); err != nil {
			warns = append(warns, fmt.Sprintf("清理沙箱网络接入（veth/nft）失败: %v", err))
		}
		cancel()
		c.network = nil
	}
	if c.execDir != "" {
		if err := os.RemoveAll(c.execDir); err != nil {
			warns = append(warns, fmt.Sprintf("清理执行目录失败: %v", err))
		}
		c.execDir = ""
	}
	return warns
}

// prepareCgroup 在执行级创建 cgroup v2 目录并写入限额（20.2.2）；不可用时返回 UnsupportedError（环境前置缺失）。
func (m *Manager) prepareCgroup(execID string, limits Limits) (*cgroup, error) {
	root := m.cfg.CgroupRoot
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, &UnsupportedError{Reason: fmt.Sprintf("cgroup 不可用：无法创建 cgroup 父目录 %q（%v）；容器需将 cgroup v2 子树委派给 root 且 /sys/fs/cgroup 可写（15.3.3）", root, err)}
	}
	if !isCgroup2(root) {
		return nil, &UnsupportedError{Reason: fmt.Sprintf("cgroup 不可用：%q 不在 cgroup2 挂载上", root)}
	}
	if err := ensureCgroupControllers(root, limits); err != nil {
		return nil, &UnsupportedError{Reason: fmt.Sprintf("cgroup 控制器未委派：%v", err)}
	}
	dir := filepath.Join(root, "exec-"+execID)
	cg, err := newCgroup(dir, limits)
	if err != nil {
		return nil, &UnsupportedError{Reason: fmt.Sprintf("创建执行 cgroup 失败：%v", err)}
	}
	return cg, nil
}

// initExecutable 返回 init 子进程可执行文件路径：把当前二进制复制到 UsersDir/.init/zeokeel-init
// （宿主非特权 uid 可读/执行；沙箱内不可见）。每进程只复制一次（首次 Exec 时懒加载）。
func (m *Manager) initExecutable() (string, error) {
	m.initExeOnce.Do(func() {
		m.initExePath, m.initExeErr = m.prepareInitExecutable()
	})
	return m.initExePath, m.initExeErr
}

func (m *Manager) prepareInitExecutable() (string, error) {
	src, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		exe, eerr := os.Executable()
		if eerr != nil {
			return "", fmt.Errorf("读取当前可执行文件失败: %v / %v", err, eerr)
		}
		if src, err = os.ReadFile(exe); err != nil {
			return "", fmt.Errorf("读取当前可执行文件 %q 失败: %w", exe, err)
		}
	}
	dir := filepath.Join(m.cfg.UsersDir, ".init")
	if err := os.MkdirAll(dir, 0o711); err != nil {
		return "", fmt.Errorf("创建 init 二进制目录 %q 失败: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o711); err != nil {
		return "", fmt.Errorf("设置 init 二进制目录权限失败: %w", err)
	}
	dst := filepath.Join(dir, "zeokeel-init")
	tmp := fmt.Sprintf("%s.tmp-%d", dst, os.Getpid())
	// 仅需可执行（0711）：不给 host_uid 读完整平台二进制，减少攻击面。
	if err := os.WriteFile(tmp, src, 0o711); err != nil {
		return "", fmt.Errorf("写入 init 二进制 %q 失败: %w", tmp, err)
	}
	if err := os.Chmod(tmp, 0o711); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("设置 init 二进制权限失败: %w", err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("安装 init 二进制 %q 失败: %w", dst, err)
	}
	return dst, nil
}

// nextExecID 生成进程内唯一的执行标识（用作目录名/cgroup 名；满足 idRe）。
func (m *Manager) nextExecID() string {
	seq := m.seq.Add(1)
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("e%d-%d-%d", os.Getpid(), seq, time.Now().UnixNano()%1_000_000)
	}
	return fmt.Sprintf("e%d-%d-%s", os.Getpid(), seq, hex.EncodeToString(b[:]))
}

// killSandboxProcess 杀掉整个沙箱：cgroup.kill（若有）、进程组（-pgid）、pidns init（pid）。幂等，忽略已退出错误。
func killSandboxProcess(pid int, cg *cgroup) {
	if cg != nil {
		_ = cg.Kill(context.Background())
	}
	if pid <= 0 {
		return
	}
	_ = unix.Kill(-pid, unix.SIGKILL)
	_ = unix.Kill(pid, unix.SIGKILL)
}

// unmountStage 卸载父进程暂存挂载点（MNT_DETACH 避免子进程持有旧引用时阻塞）。
func unmountStage(mounted *bool, path string) error {
	if !*mounted || path == "" {
		return nil
	}
	err := unix.Unmount(path, unix.MNT_DETACH)
	if err == nil || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOENT) {
		*mounted = false
		return nil
	}
	return fmt.Errorf("卸载 %q 失败: %w", path, err)
}

// waitForWait 带超时等待 cmd.Wait 结果。
func waitForWait(ch <-chan error, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case err := <-ch:
		return err
	case <-t.C:
		return ErrWaitTimeout
	}
}

// isUnsupportedStartError 判断 cmd.Start 失败是否源于环境不支持（userns/权限/内核缺失）。
func isUnsupportedStartError(err error) bool {
	for _, target := range []error{syscall.EPERM, syscall.EINVAL, syscall.ENOSYS, syscall.EOPNOTSUPP} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// parseInitStatusLine 解析 init 状态行："ERR <stage>: <msg>" 或 "UNSUPPORTED <stage>: <msg>"。
func parseInitStatusLine(line string, unsupported bool) error {
	rest := strings.TrimPrefix(line, "UNSUPPORTED ")
	if !unsupported {
		rest = strings.TrimPrefix(line, "ERR ")
	}
	stage, msg, ok := strings.Cut(rest, ": ")
	if !ok {
		stage, msg = "init", rest
	}
	return &SetupError{Stage: stage, Unsupported: unsupported, Err: errors.New(msg)}
}

func truncateForError(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
