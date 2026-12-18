package sandbox

import (
	"errors"
	"strings"
	"testing"
)

func TestDiskModeResolve(t *testing.T) {
	probeErr := errors.New("缺少 /dev/loop-control")
	cases := []struct {
		req      string
		probe    error
		want     string
		reasonIn string
	}{
		{"", nil, DiskModeMeasure, ""}, // 零值保持旧行为（配置层默认 auto）
		{"auto", nil, DiskModeImage, ""},
		{"auto", probeErr, DiskModeMeasure, "软限制"},
		{"image", nil, DiskModeImage, ""},
		{"image", probeErr, DiskModeMeasure, "不可用"},
		{"measure", nil, DiskModeMeasure, "measure"},
	}
	for _, c := range cases {
		mode, reason := resolveDiskMode(c.req, c.probe)
		if mode != c.want {
			t.Errorf("resolveDiskMode(%q,%v)=%s，期望 %s", c.req, c.probe, mode, c.want)
		}
		if c.reasonIn != "" && !strings.Contains(reason, c.reasonIn) {
			t.Errorf("resolveDiskMode(%q,%v) 原因 %q 应包含 %q", c.req, c.probe, reason, c.reasonIn)
		}
		if c.probe != nil && !strings.Contains(reason, c.probe.Error()) {
			t.Errorf("原因应带探测错误：%q", reason)
		}
	}
	if err := validateDiskMode("bogus"); err == nil {
		t.Error("非法模式应报错")
	}
	for _, m := range []string{"", "auto", "image", "measure"} {
		if err := validateDiskMode(m); err != nil {
			t.Errorf("%q 应合法: %v", m, err)
		}
	}
}

func TestDiskResizePlan(t *testing.T) {
	const mb = int64(1 << 20)
	cases := []struct {
		name               string
		visible, want, use int64
		busy               bool
		action             diskResizeAction
		msgIn              string
	}{
		{"相等不动", 200 * mb, 200 * mb, 10 * mb, false, resizeNone, ""},
		{"1MB 内视为相等", 200*mb - mb/2, 200 * mb, 10 * mb, false, resizeNone, ""},
		{"变大在线扩容", 200 * mb, 300 * mb, 10 * mb, true, resizeGrow, ""},
		{"变小且用量允许", 300 * mb, 200 * mb, 50 * mb, false, resizeShrink, ""},
		{"变小但有命令在执行", 300 * mb, 200 * mb, 50 * mb, true, resizeDefer, "执行"},
		{"变小但用量超过新上限", 300 * mb, 200 * mb, 250 * mb, false, resizeRefuse, "250 MB"},
		{"变小用量贴近新上限（留余量）", 300 * mb, 200 * mb, 199 * mb, false, resizeRefuse, "清理"},
	}
	for _, c := range cases {
		a, msg := planDiskResize(c.visible, c.want, c.use, c.busy)
		if a != c.action {
			t.Errorf("%s: action=%v，期望 %v（%s）", c.name, a, c.action, msg)
		}
		if c.msgIn != "" && !strings.Contains(msg, c.msgIn) {
			t.Errorf("%s: 说明 %q 应包含 %q", c.name, msg, c.msgIn)
		}
	}
}

func TestDiskImageFitSize(t *testing.T) {
	const mb = int64(1 << 20)
	// 文件 200MB、可见 185MB、目标 200MB → 文件扩到 215MB
	if got := fitImageFileSize(200*mb, 185*mb, 200*mb); got != 215*mb {
		t.Errorf("fitImageFileSize=%d，期望 %d", got/mb, 215)
	}
	// 已达到（1MB 内）→ 不变
	if got := fitImageFileSize(215*mb, 200*mb-mb/2, 200*mb); got != 215*mb {
		t.Errorf("已达到时不应改变文件大小，得到 %d", got/mb)
	}
	// 结果按 4KB 对齐
	if got := fitImageFileSize(100*mb, 90*mb+123, 100*mb); got%4096 != 0 {
		t.Errorf("文件大小应 4KB 对齐：%d", got)
	}
}

func TestDiskImagePaths(t *testing.T) {
	d := newDiskManager("/var/lib/zeokeel/users", "auto")
	img, err := d.imagePath("u-1")
	if err != nil || img != "/var/lib/zeokeel/users/.disks/u-1.img" {
		t.Fatalf("imagePath=%q err=%v", img, err)
	}
	if _, err := d.imagePath("../x"); err == nil {
		t.Fatal("非法用户标识应报错")
	}
}

func TestParseMountInfoFor(t *testing.T) {
	info := `22 1 8:2 / / rw,relatime shared:1 - ext4 /dev/sda2 rw
100 22 7:3 / /var/lib/zeokeel/users/u-1 rw,nosuid,nodev,relatime shared:50 - ext4 /dev/loop3 rw
101 22 0:50 / /var/lib/zeokeel/users/u-2/workspace rw - tmpfs tmpfs rw
102 100 7:4 / /var/lib/zeokeel/users/u-1/sessions/rt-1 rw,nosuid,nodev,relatime shared:51 - ext4 /dev/loop4 rw
`
	src, ok := mountSourceAt(info, "/var/lib/zeokeel/users/u-1")
	if !ok || src != "/dev/loop3" {
		t.Fatalf("mountSourceAt=%q,%v", src, ok)
	}
	if _, ok := mountSourceAt(info, "/var/lib/zeokeel/users/u-2"); ok {
		t.Fatal("u-2 本身不是挂载点")
	}
	// 会话临时镜像挂在用户镜像之内：先卸深的（ADR-462）
	pts := loopMountsUnder(info, "/var/lib/zeokeel/users")
	if len(pts) != 2 || pts[0] != "/var/lib/zeokeel/users/u-1/sessions/rt-1" || pts[1] != "/var/lib/zeokeel/users/u-1" {
		t.Fatalf("loopMountsUnder=%v", pts)
	}
}
