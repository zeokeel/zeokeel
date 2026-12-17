package sandbox

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// lockedBuffer 是并发安全的输出收集器（StderrTee 在复制 goroutine 里写）。
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestIntegrationStdioPipes 验证命令型 MCP 需要的双向管道（ADR-414）：平台写 stdin、边执行边读 stdout（不等命令结束），
// stderr 同步转给调用方；关闭 stdin 后命令自然退出；head/tail 采集照常。
func TestIntegrationStdioPipes(t *testing.T) {
	f := newFixture(t)
	s := f.session("rt-stdio", 100001)
	tok := f.nextToken()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW := io.Pipe()
	var stderr lockedBuffer
	type res struct {
		r   *ExecResult
		err error
	}
	done := make(chan res, 1)
	go func() {
		r, err := f.m.Exec(context.Background(), ExecRequest{Session: s, Command: []string{"/bin/helper", "echo-stdin", tok},
			Timeout: 30 * time.Second, Stdin: inR, StdoutTee: outW, StderrTee: &stderr})
		_ = outW.Close()
		done <- res{r, err}
	}()
	lines := bufio.NewReader(outR)
	for i, msg := range []string{"hello", "第二行"} {
		if _, err := inW.WriteString(msg + "\n"); err != nil {
			t.Fatalf("写 stdin: %v", err)
		}
		got := make(chan string, 1)
		go func() {
			l, _ := lines.ReadString('\n')
			got <- l
		}()
		select {
		case l := <-got:
			if strings.TrimSpace(l) != "echo:"+msg {
				t.Fatalf("第 %d 行回显 = %q", i, l)
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("第 %d 行 15 秒内没有从 stdout 读到回显（输出没有边执行边转发）", i)
		}
	}
	_ = inW.Close()
	go func() { _, _ = io.Copy(io.Discard, outR) }()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("Exec: %v", r.err)
		}
		if r.r.ExitCode != 0 {
			t.Fatalf("退出码 %d stderr=%q", r.r.ExitCode, r.r.StderrHead)
		}
		if !strings.Contains(string(r.r.StdoutHead), "echo:hello") {
			t.Fatalf("head 采集缺少回显：%q", r.r.StdoutHead)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("关闭 stdin 后命令没有退出")
	}
	if !strings.Contains(stderr.String(), "got 5 bytes") {
		t.Fatalf("stderr 没有转给调用方：%q", stderr.String())
	}
	_ = inR.Close()
}

// startStdioProc 以长驻进程通道（Concurrent）启动 echo-stdin，返回写端、逐行读取器与结束通道。
func startStdioProc(t *testing.T, f *fixture, s Session, ctx context.Context) (*os.File, *bufio.Reader, chan error) {
	t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		_, err := f.m.Exec(ctx, ExecRequest{Session: s, Command: []string{"/bin/helper", "echo-stdin", f.nextToken()},
			Timeout: 60 * time.Second, Stdin: inR, StdoutTee: outW, Concurrent: true})
		_ = outW.Close()
		_ = inR.Close()
		done <- err
	}()
	t.Cleanup(func() { _ = inW.Close(); go func() { _, _ = io.Copy(io.Discard, outR) }() })
	return inW, bufio.NewReader(outR), done
}

func echoOnce(t *testing.T, w *os.File, r *bufio.Reader, msg string) {
	t.Helper()
	if _, err := w.WriteString(msg + "\n"); err != nil {
		t.Fatalf("写 stdin: %v", err)
	}
	got := make(chan string, 1)
	go func() {
		l, _ := r.ReadString('\n')
		got <- l
	}()
	select {
	case l := <-got:
		if strings.TrimSpace(l) != "echo:"+msg {
			t.Fatalf("回显 = %q，期望 echo:%s", l, msg)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("15 秒内没有读到 %q 的回显（长驻进程被串行化了？）", msg)
	}
}

// TestIntegrationConcurrentProcs 验证同一会话运行时里多个长驻进程（命令型 MCP，ADR-414）并发运行：
// 两个进程同时存活并各自应答；期间普通命令照常执行；DestroySession 会等长驻进程退出后才删会话目录。
func TestIntegrationConcurrentProcs(t *testing.T) {
	f := newFixture(t)
	s := f.session("rt-procs", 100001)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w1, r1, d1 := startStdioProc(t, f, s, ctx)
	w2, r2, d2 := startStdioProc(t, f, s, ctx)
	echoOnce(t, w1, r1, "甲")
	echoOnce(t, w2, r2, "乙")
	echoOnce(t, w1, r1, "甲2")
	// 普通命令不被长驻进程挡住。
	res, err := f.runHelper(t, s, 20*time.Second, "id")
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("长驻进程运行期间普通命令失败: res=%+v err=%v", res, err)
	}
	// 一个进程退出不影响另一个。
	_ = w1.Close()
	select {
	case err := <-d1:
		if err != nil {
			t.Fatalf("进程 1 退出异常: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("关闭 stdin 后进程 1 没有退出")
	}
	echoOnce(t, w2, r2, "乙2")
	// DestroySession 等待长驻进程退出：先取消，再销毁，不报错。
	cancel()
	dctx, dcancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer dcancel()
	if err := f.m.DestroySession(dctx, s.UserID, s.RuntimeID); err != nil {
		t.Fatalf("DestroySession: %v", err)
	}
	select {
	case <-d2:
	case <-time.After(5 * time.Second):
		t.Fatal("DestroySession 返回后长驻进程还没结束")
	}
}

// TestIntegrationConcurrentProcRealRootfsDirs 复现试用环境的问题（r7 走查）：真实镜像里有宿主 root 属主的 /dev 等目录，
// 长驻进程用执行级私有 upper 时没有预建目录骨架，init 在新根里建 /dev/pts 等挂载点失败（permission denied），
// 命令型自定义连接一律"没能启动"。私有 upper 也要和会话 upper 一样镜像 lower 的目录骨架。
func TestIntegrationConcurrentProcRealRootfsDirs(t *testing.T) {
	f := newFixture(t)
	lower := filepath.Join(f.base, "rootfs", f.sha)
	for _, d := range []string{"dev", "run", "tmp"} {
		if err := os.MkdirAll(filepath.Join(lower, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s := f.session("rt-proc-dirs", 100001)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w, r, d := startStdioProc(t, f, s, ctx)
	select {
	case err := <-d:
		t.Fatalf("长驻进程没能启动: %v", err)
	case <-time.After(1500 * time.Millisecond):
	}
	echoOnce(t, w, r, "ok")
	_ = w.Close()
	select {
	case err := <-d:
		if err != nil {
			t.Fatalf("进程退出异常: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("关闭 stdin 后进程没有退出")
	}
}
