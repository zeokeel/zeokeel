package sandbox

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ADR-385：可配置只读挂载（连接器目录挂到 /opt/zeokeel/connectors/<名称>）。

func TestValidateReadOnlyMounts(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	b := filepath.Join(dir, "b")
	file := filepath.Join(dir, "f")
	for _, d := range []string{a, b} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ok := []ReadOnlyMount{{Source: a, Target: "/opt/zeokeel/connectors/lark"}, {Source: b, Target: "/opt/zeokeel/connectors/dws"}}
	if err := validateReadOnlyMounts(ok); err != nil {
		t.Fatalf("合法挂载被拒绝: %v", err)
	}
	if err := validateReadOnlyMounts(nil); err != nil {
		t.Fatalf("空列表应合法: %v", err)
	}
	many := make([]ReadOnlyMount, 0, maxReadOnlyMounts+1)
	for i := 0; i <= maxReadOnlyMounts; i++ {
		many = append(many, ReadOnlyMount{Source: a, Target: "/opt/zeokeel/connectors/c" + strings.Repeat("x", i+1)})
	}
	cases := []struct {
		name string
		in   []ReadOnlyMount
		want string
	}{
		{"源为相对路径", []ReadOnlyMount{{Source: "rel", Target: "/opt/zeokeel/connectors/x"}}, "绝对路径"},
		{"源不存在", []ReadOnlyMount{{Source: filepath.Join(dir, "nope"), Target: "/opt/zeokeel/connectors/x"}}, "不存在"},
		{"源不是目录", []ReadOnlyMount{{Source: file, Target: "/opt/zeokeel/connectors/x"}}, "不是目录"},
		{"目标不在 /opt/zeokeel 下", []ReadOnlyMount{{Source: a, Target: "/etc/x"}}, "/opt/zeokeel/"},
		{"目标为 /opt/zeokeel 本身", []ReadOnlyMount{{Source: a, Target: "/opt/zeokeel"}}, "/opt/zeokeel/"},
		{"目标未规范化", []ReadOnlyMount{{Source: a, Target: "/opt/zeokeel/connectors/../../../etc"}}, "规范化"},
		{"目标重复", []ReadOnlyMount{{Source: a, Target: "/opt/zeokeel/connectors/x"}, {Source: b, Target: "/opt/zeokeel/connectors/x"}}, "重叠"},
		{"目标嵌套", []ReadOnlyMount{{Source: a, Target: "/opt/zeokeel/connectors"}, {Source: b, Target: "/opt/zeokeel/connectors/x"}}, "重叠"},
		{"数量超限", many, "最多"},
	}
	for _, c := range cases {
		err := validateReadOnlyMounts(c.in)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s：err = %v，应包含 %q", c.name, err, c.want)
		}
	}
}

func TestInitSpecCarriesReadOnlyMounts(t *testing.T) {
	spec := initSpec{Version: 1, ReadOnly: []ReadOnlyMount{{Source: "/srv/c/lark/1.0", Target: "/opt/zeokeel/connectors/lark"}}}
	b64, err := encodeInitSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	var got initSpec
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.ReadOnly) != 1 || got.ReadOnly[0].Target != "/opt/zeokeel/connectors/lark" {
		t.Fatalf("initSpec 未携带只读挂载：%+v", got.ReadOnly)
	}
}

func writeConnTestTar(t *testing.T, entries map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, body := range entries {
		mode := int64(0o644)
		if strings.Contains(name, "/bin/") {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg, ModTime: time.Unix(1700000000, 0)}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "pkg.tar")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExtractTarSafe(t *testing.T) {
	p := writeConnTestTar(t, map[string]string{"demo/connector.yaml": "name: demo\n", "demo/bin/linux-amd64/demo": "#!/bin/sh\n"})
	dest := t.TempDir()
	n, _, err := ExtractTarSafe(context.Background(), p, dest)
	if err != nil {
		t.Fatal(err)
	}
	if n < 2 {
		t.Fatalf("条目数 = %d", n)
	}
	fi, err := os.Stat(filepath.Join(dest, "demo", "bin", "linux-amd64", "demo"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Fatalf("可执行文件权限应归一为 0755，得到 %v", fi.Mode().Perm())
	}
	bad := writeConnTestTar(t, map[string]string{"../evil": "x"})
	if _, _, err := ExtractTarSafe(context.Background(), bad, t.TempDir()); !errors.Is(err, ErrRootfsInvalid) {
		t.Fatalf("路径穿越应被拒绝，得到 %v", err)
	}
}

// 真实沙箱：挂载可读、可执行、不可写；未挂载的目录不可见。
func TestIntegrationReadOnlyMounts(t *testing.T) {
	f := newFixture(t)
	base := traversableTempDir(t)
	src := filepath.Join(base, "connectors", "demo", "1.0.0")
	if err := os.MkdirAll(filepath.Join(src, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFileT(t, filepath.Join(src, "connector.yaml"), "name: demo\n", 0o644)
	copyFile(t, helperBinary(t), filepath.Join(src, "bin", "demo"), 0o755)
	s := f.session("rt-romount", 100006)
	mounts := []ReadOnlyMount{{Source: src, Target: "/opt/zeokeel/connectors/demo"}}
	run := func(argv ...string) *ExecResult {
		t.Helper()
		res, err := f.m.Exec(context.Background(), ExecRequest{Session: s, Command: append(argv, f.nextToken()), Timeout: 15 * time.Second, ReadOnlyMounts: mounts})
		if err != nil {
			t.Fatalf("Exec(%v) 失败: %v", argv, err)
		}
		return res
	}
	res := run("/bin/helper", "read", "/opt/zeokeel/connectors/demo/connector.yaml")
	if !strings.Contains(string(res.StdoutHead), "name: demo") {
		t.Fatalf("挂载目录应可读，输出 %q stderr %q", res.StdoutHead, res.StderrHead)
	}
	res = run("/opt/zeokeel/connectors/demo/bin/demo", "print", "exec-ok")
	if res.ExitCode != 0 || !strings.Contains(string(res.StdoutHead), "exec-ok") {
		t.Fatalf("挂载目录里的程序应可执行，exit=%d 输出 %q stderr %q", res.ExitCode, res.StdoutHead, res.StderrHead)
	}
	res = run("/bin/helper", "trywrite", "/opt/zeokeel/connectors/demo/x.txt", "x")
	if !strings.Contains(string(res.StdoutHead), "write-denied") {
		t.Fatalf("挂载目录应只读，输出 %q", res.StdoutHead)
	}
	if _, err := os.Stat(filepath.Join(src, "x.txt")); err == nil {
		t.Fatal("沙箱写穿到了宿主连接器目录")
	}
	// 不带挂载的执行看不到连接器目录。
	res2, err := f.m.Exec(context.Background(), ExecRequest{Session: f.session("rt-romount-2", 100007), Command: []string{"/bin/helper", "tryread", "/opt/zeokeel/connectors/demo/connector.yaml", f.nextToken()}, Timeout: 15 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(res2.StdoutHead), "read-denied") {
		t.Fatalf("未开放的连接器不应可见，输出 %q", res2.StdoutHead)
	}
}
