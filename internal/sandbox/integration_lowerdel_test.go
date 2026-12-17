package sandbox

import (
	"strings"
	"testing"
	"time"
)

// 评审 #7（ADR-190）：会话级可写系统层应能删除 rootfs 自带的目录与文件（apt/pip/npm -g 替换系统文件的前提之一）。
// userns 内 overlay 写不了 trusted.overlay.*，删除 lower 目录曾返回 EIO；改为优先 userxattr 挂载后应成功，
// 且删除在同一会话的后续执行中保持（白化记录在会话 upper）。
func TestIntegrationDeleteLowerEntries(t *testing.T) {
	f := newFixture(t)
	s := f.session("rt-lowerdel", 100004)
	for _, p := range []string{"/opt/empty", "/lower.txt", "/opt/pkg/f.txt", "/opt/pkg"} {
		res, err := f.runHelper(t, s, 15*time.Second, "rm", p)
		if err != nil {
			t.Fatalf("Exec(rm %s) 失败: %v", p, err)
		}
		if out := string(res.StdoutHead); !strings.Contains(out, "rm-ok") {
			t.Fatalf("删除 rootfs 自带的 %s 应成功，输出 %q stderr %q", p, out, res.StderrHead)
		}
	}
	res, err := f.runHelper(t, s, 15*time.Second, "ls", "/opt")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(res.StdoutHead), "empty") {
		t.Fatalf("删除应在同会话后续执行中保持，/opt 列表：%q", res.StdoutHead)
	}
	// 其它会话不受影响（lower 只读共享）。
	res, err = f.runHelper(t, f.session("rt-lowerdel-2", 100005), 15*time.Second, "ls", "/opt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res.StdoutHead), "empty") {
		t.Fatalf("其它会话应仍能看到 rootfs 自带目录，/opt 列表：%q", res.StdoutHead)
	}
}
