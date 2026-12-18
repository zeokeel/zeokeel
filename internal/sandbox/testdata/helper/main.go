// Command helper 是 internal/sandbox 集成测试使用的静态测试程序，被放入最小 rootfs 的 /bin/helper，
// 在真实沙箱里验证 uid 映射、只读 lower + 可写 upper、workspace、输出采集、进程组回收与隔离负向用例。
// 它不属于生产代码。
package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: helper <cmd> [args]")
		os.Exit(2)
	}
	cmd := os.Args[1]
	switch cmd {
	case "id":
		groups, _ := os.Getgroups()
		fmt.Printf("uid=%d euid=%d gid=%d egid=%d groups=%v\n", os.Getuid(), os.Geteuid(), os.Getgid(), os.Getegid(), groups)
	case "status":
		printStatus()
	case "probe":
		groups, _ := os.Getgroups()
		fmt.Printf("uid=%d euid=%d gid=%d egid=%d groups=%v\n", os.Getuid(), os.Geteuid(), os.Getgid(), os.Getegid(), groups)
		printStatus()
		if wd, err := os.Getwd(); err == nil {
			fmt.Printf("cwd=%s\n", wd)
		} else {
			fmt.Printf("cwd-err=%v\n", err)
		}
		if hn, err := os.Hostname(); err == nil {
			fmt.Printf("hostname=%s\n", hn)
		} else {
			fmt.Printf("hostname-err=%v\n", err)
		}
		if p, err := os.Readlink("/proc/1/root"); err == nil {
			fmt.Printf("proc1root=%s\n", p)
		} else {
			fmt.Printf("proc1root-err=%v\n", err)
		}
		if p, err := os.Readlink("/proc/self/root"); err == nil {
			fmt.Printf("procselfroot=%s\n", p)
		} else {
			fmt.Printf("procselfroot-err=%v\n", err)
		}
		if b, err := os.ReadFile("/lower.txt"); err == nil {
			fmt.Printf("lower=%s\n", strings.TrimSpace(string(b)))
		} else {
			fmt.Printf("lower-err=%v\n", err)
		}
	case "statfs":
		// statfs <path>：打印文件系统总量与可用量（MB），用于验证沙箱内 df 看到的上限（ADR-462）
		var st syscall.Statfs_t
		if err := syscall.Statfs(os.Args[2], &st); err != nil {
			fmt.Printf("statfs-err=%v\n", err)
			os.Exit(1)
		}
		bs := int64(st.Bsize)
		fmt.Printf("statfs-ok total=%d avail=%d\n", int64(st.Blocks)*bs>>20, int64(st.Bavail)*bs>>20)
	case "fill":
		// fill <path> <MB>：写入指定大小的文件（不经 argv 传内容）
		mb, _ := strconv.Atoi(arg(os.Args[2:], 1))
		_ = os.MkdirAll(filepath.Dir(os.Args[2]), 0o755)
		if err := os.WriteFile(os.Args[2], make([]byte, mb<<20), 0o644); err != nil {
			fmt.Printf("fill-err: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("fill-ok")
	case "write":
		writeFile(cmd, os.Args[2:], false)
	case "trywrite":
		writeFile(cmd, os.Args[2:], true)
	case "read":
		readFile(cmd, os.Args[2:], false)
	case "tryread":
		readFile(cmd, os.Args[2:], true)
	case "emit":
		emit()
	case "emit2":
		emit()
	case "tree":
		tree(os.Args[2:])
	case "sleep":
		ms, _ := strconv.Atoi(arg(os.Args[2:], 0))
		time.Sleep(time.Duration(ms) * time.Millisecond)
	case "env":
		fmt.Printf("%s=%s\n", arg(os.Args[2:], 0), os.Getenv(arg(os.Args[2:], 0)))
	case "cwd":
		wd, err := os.Getwd()
		if err != nil {
			fmt.Printf("cwd-err=%v\n", err)
			os.Exit(1)
		}
		fmt.Printf("cwd=%s\n", wd)
	case "hostname":
		hn, err := os.Hostname()
		if err != nil {
			fmt.Printf("hostname-err=%v\n", err)
			os.Exit(1)
		}
		fmt.Printf("hostname=%s\n", hn)
	case "trymount":
		if err := os.MkdirAll("/tmp/mnt", 0o755); err != nil {
			fmt.Printf("mkdir-err=%v\n", err)
			return
		}
		if err := syscall.Mount("tmpfs", "/tmp/mnt", "tmpfs", 0, ""); err != nil {
			fmt.Printf("mount-denied=%v\n", err)
			return
		}
		fmt.Println("mount-ok")
	case "exit":
		code, _ := strconv.Atoi(arg(os.Args[2:], 0))
		os.Exit(code)
	case "lo":
		ifs, err := net.Interfaces()
		if err != nil {
			fmt.Printf("lo-err=%v\n", err)
			return
		}
		for _, ifc := range ifs {
			fmt.Printf("iface=%s flags=%s\n", ifc.Name, ifc.Flags)
		}
	case "fds":
		ents, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			fmt.Printf("fds-err=%v\n", err)
			return
		}
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		fmt.Printf("fds=%s\n", strings.Join(names, ","))
	case "print":
		fmt.Println(arg(os.Args[2:], 0))
	case "stat":
		statPath(os.Args[2:])
	case "ls":
		listDir(os.Args[2:])
	case "tcpconnect":
		tcpConnect(os.Args[2:])
	case "httpget":
		httpGet(os.Args[2:])
	case "echo-stdin":
		// 逐行把 stdin 回显到 stdout（加前缀 echo:），每行同时在 stderr 记一行；stdin 结束即退出（stdio 管道测试）。
		buf := make([]byte, 0, 4096)
		one := make([]byte, 1)
		for {
			n, err := os.Stdin.Read(one)
			if n == 1 {
				if one[0] == '\n' {
					fmt.Printf("echo:%s\n", buf)
					fmt.Fprintf(os.Stderr, "got %d bytes\n", len(buf))
					buf = buf[:0]
				} else {
					buf = append(buf, one[0])
				}
			}
			if err != nil {
				return
			}
		}
	case "rm":
		if err := os.Remove(arg(os.Args[2:], 0)); err != nil {
			fmt.Printf("rm-err=%v\n", err)
			return
		}
		fmt.Println("rm-ok")
	default:
		fmt.Fprintf(os.Stderr, "unknown helper command: %s\n", cmd)
		os.Exit(2)
	}
}

// statPath 打印路径的跟随符号链接后的状态（socket 类型/权限/属主/大小），供桥注入与 token 权限测试使用。
func statPath(args []string) {
	path := arg(args, 0)
	fi, err := os.Stat(path)
	if err != nil {
		fmt.Printf("stat-err=%v\n", err)
		os.Exit(1)
	}
	uid, gid := -1, -1
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		uid, gid = int(st.Uid), int(st.Gid)
	}
	fmt.Printf("stat-ok: socket=%t perm=%04o uid=%d gid=%d size=%d\n", fi.Mode()&os.ModeSocket != 0, fi.Mode().Perm(), uid, gid, fi.Size())
}

// listDir 打印目录项（排序后逗号分隔），供 /run/zeokeel 内容/残留检查。
func listDir(args []string) {
	dir := arg(args, 0)
	ents, err := os.ReadDir(dir)
	if err != nil {
		fmt.Printf("ls-err=%v\n", err)
		os.Exit(1)
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	fmt.Printf("ls-ok: %s\n", strings.Join(names, ","))
}

// tcpConnect 在沙箱（或指定 netns）内对 host:port 发起 TCP 连接，写入 payload 并读取响应（用于 veth/nft 透明重定向测试）。
// 用法：helper tcpconnect <host:port> <payload> [timeout-ms]；成功打印 tcp-recv: <响应>；失败打印 tcp-err=... 并退出 1。
func tcpConnect(args []string) {
	target := arg(args, 0)
	payload := arg(args, 1)
	ms := 3000
	if v, err := strconv.Atoi(arg(args, 2)); err == nil && v > 0 {
		ms = v
	}
	conn, err := net.DialTimeout("tcp", target, time.Duration(ms)*time.Millisecond)
	if err != nil {
		fmt.Printf("tcp-err=dial: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Duration(ms) * time.Millisecond))
	if _, err := conn.Write([]byte(payload)); err != nil {
		fmt.Printf("tcp-err=write: %v\n", err)
		os.Exit(1)
	}
	buf := make([]byte, 4096)
	n, err := conn.Read(buf)
	if err != nil && n == 0 {
		fmt.Printf("tcp-err=read: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("tcp-recv: %s\n", strings.TrimSpace(string(buf[:n])))
}

// httpGet 使用 HTTP_PROXY/HTTPS_PROXY（若设置）经显式 HTTP 代理请求 URL（用于默认 Exec 网络接入的 HTTP 代理路径测试）：
// 用法：helper httpget <url>；成功打印 http-recv: <响应体>；失败打印 http-err=... 并退出 1。
func httpGet(args []string) {
	target := arg(args, 0)
	if target == "" {
		fmt.Println("http-err=missing url")
		os.Exit(2)
	}
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	client := &http.Client{Transport: tr, Timeout: 6 * time.Second}
	resp, err := client.Get(target)
	if err != nil {
		fmt.Printf("http-err=%v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		fmt.Printf("http-err=read: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("http-recv: %s\n", strings.TrimSpace(string(body)))
}

func arg(args []string, i int) string {
	if i < len(args) {
		return args[i]
	}
	return ""
}

func printStatus() {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		fmt.Printf("status-err=%v\n", err)
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		for _, key := range []string{"Uid:", "Gid:", "Groups:", "CapInh:", "CapPrm:", "CapEff:", "NoNewPrivs:", "NSpid:"} {
			if strings.HasPrefix(line, key) {
				fmt.Printf("status.%s\n", line)
			}
		}
	}
}

func writeFile(name string, args []string, tolerant bool) {
	path := arg(args, 0)
	content := arg(args, 1)
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	err := os.WriteFile(path, []byte(content), 0o644)
	if err != nil {
		if tolerant {
			fmt.Printf("write-denied: %v\n", err)
			return
		}
		fmt.Printf("write-err: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("write-ok")
}

func readFile(name string, args []string, tolerant bool) {
	path := arg(args, 0)
	b, err := os.ReadFile(path)
	if err != nil {
		if tolerant {
			fmt.Printf("read-denied: %v\n", err)
			return
		}
		fmt.Printf("read-err: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("read-ok: %s\n", strings.TrimSpace(string(b)))
}

// emit 向 stdout 与 stderr 各写 20000 字节的可预测序列（stdout: 'A'+i%26，stderr: 'a'+i%26）。
func emit() {
	n := 20000
	out := make([]byte, n)
	errb := make([]byte, n)
	for i := 0; i < n; i++ {
		out[i] = byte('A' + i%26)
		errb[i] = byte('a' + i%26)
	}
	_, _ = os.Stdout.Write(out)
	_, _ = os.Stderr.Write(errb)
}

// tree 派生子进程（同进程组）并睡眠，用于验证超时/取消时整个进程组与 pid namespace 被清理。
func tree(args []string) {
	n, _ := strconv.Atoi(arg(args, 0))
	ms, _ := strconv.Atoi(arg(args, 1))
	token := arg(args, 2)
	fmt.Printf("tree-start pid=%d token=%s\n", os.Getpid(), token)
	ok, fail := 0, 0
	var procs []*exec.Cmd
	for i := 0; i < n; i++ {
		c := exec.Command(os.Args[0], "sleep", strconv.Itoa(ms), token)
		c.Stdout = nil
		c.Stderr = nil
		if err := c.Start(); err != nil {
			fail++
			fmt.Printf("spawn-err=%v\n", err)
			continue
		}
		ok++
		procs = append(procs, c)
	}
	fmt.Printf("spawn-ok=%d spawn-err=%d\n", ok, fail)
	time.Sleep(time.Duration(ms) * time.Millisecond)
	for _, c := range procs {
		_ = c.Wait()
	}
}
