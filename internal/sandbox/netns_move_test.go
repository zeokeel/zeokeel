package sandbox

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// 把沙箱侧 veth 移入沙箱 netns 不得依赖 CAP_SYS_PTRACE（ADR-496）：Docker 默认不给这项能力，
// 新版 iproute2 的 `ip link set <dev> netns <pid>` 会先打开 /proc/<pid>/ns/net，沙箱进程属主是映射后的 uid，
// 没有 CAP_SYS_PTRACE 时被拒（Invalid "netns" value），所有沙箱都没有网络。
//
// 本测试在去掉 CAP_SYS_PTRACE 的子进程里执行移动步骤（重新执行测试二进制），目标是属主为 uid 100000 的 netns。
func TestMoveGuestVethWithoutPtrace(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过真实网络测试")
	}
	if os.Geteuid() != 0 {
		t.Skip("需要 root")
	}
	for _, bin := range []string{"ip", "unshare", "setpriv"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("缺少 %s", bin)
		}
	}
	guest := exec.Command("unshare", "-U", "--map-users=0:100000:1", "--map-groups=0:100000:1", "--setuid=0", "--setgid=0", "-n", "sleep", "30")
	if err := guest.Start(); err != nil {
		t.Skipf("unshare 不可用：%v", err)
	}
	t.Cleanup(func() { _ = guest.Process.Kill(); _ = guest.Wait() })
	pid := guest.Process.Pid
	deadline := time.Now().Add(3 * time.Second)
	for {
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
		if strings.Contains(string(b), "Uid:\t100000") {
			break
		}
		if time.Now().After(deadline) {
			t.Skipf("沙箱进程 uid 未映射为 100000：%s", b)
		}
		time.Sleep(20 * time.Millisecond)
	}
	host, peer := "zeokeel-hmv0001", "zeokeel-gmv0001"
	_ = exec.Command("ip", "link", "del", host).Run()
	if out, err := exec.Command("ip", "link", "add", host, "type", "veth", "peer", "name", peer).CombinedOutput(); err != nil {
		t.Skipf("不能创建 veth：%v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("ip", "link", "del", host).Run() })

	cmd := (&NetPlan{GuestVeth: peer}).moveGuestCommand(pid)
	child := exec.Command("setpriv", "--bounding-set=-sys_ptrace", "--inh-caps=-sys_ptrace", os.Args[0], "-test.run=^TestHelperRunNetCommand$")
	child.Env = append(os.Environ(), "ZEOKEEL_TEST_NETCMD="+cmd.Name+"\x1f"+strings.Join(cmd.Args, "\x1f"))
	out, err := child.CombinedOutput()
	if err != nil {
		t.Fatalf("去掉 CAP_SYS_PTRACE 后移动 veth 失败：%v\n%s", err, out)
	}
	if _, err := net.InterfaceByName(peer); err == nil {
		t.Fatalf("%s 仍在当前 netns，没有移入沙箱", peer)
	}
}

// TestHelperRunNetCommand 只在 TestMoveGuestVethWithoutPtrace 的子进程里执行一条网络命令。
func TestHelperRunNetCommand(t *testing.T) {
	spec := os.Getenv("ZEOKEEL_TEST_NETCMD")
	if spec == "" {
		t.Skip("仅供子进程使用")
	}
	if b, _ := os.ReadFile("/proc/self/status"); strings.Contains(string(b), "CapEff:\t000001ffffffffff") {
		t.Fatal("子进程仍带 CAP_SYS_PTRACE")
	}
	parts := strings.Split(spec, "\x1f")
	if err := (&ExecNetRunner{}).Run(context.Background(), NetCommand{Name: parts[0], Args: parts[1:], Desc: "测试"}); err != nil {
		t.Fatal(err)
	}
}
