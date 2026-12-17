package sandbox

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateBridgeMount(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	sock := filepath.Join(dir, "task-1.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	tok := "tok-0123456789abcdef"

	if err := validateBridgeMount(nil); err != nil {
		t.Fatalf("nil bridge 应合法: %v", err)
	}
	ok := &BridgeMount{TaskID: "task-1", SocketHostPath: sock, Token: tok}
	if err := validateBridgeMount(ok); err != nil {
		t.Fatalf("合法 bridge 被拒绝: %v", err)
	}
	if err := validateBridgeFields(ok); err != nil {
		t.Fatalf("validateBridgeFields 合法 bridge 被拒绝: %v", err)
	}

	regular := filepath.Join(dir, "not-a-socket")
	if err := os.WriteFile(regular, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	longID := strings.Repeat("a", 65)
	cases := []struct {
		name string
		b    *BridgeMount
		want string
	}{
		{"taskId 为空", &BridgeMount{TaskID: "", SocketHostPath: sock, Token: tok}, "bridge.taskId"},
		{"taskId 路径穿越", &BridgeMount{TaskID: "../evil", SocketHostPath: sock, Token: tok}, "bridge.taskId"},
		{"taskId 含斜杠", &BridgeMount{TaskID: "a/b", SocketHostPath: sock, Token: tok}, "bridge.taskId"},
		{"taskId 过长", &BridgeMount{TaskID: longID, SocketHostPath: sock, Token: tok}, "bridge.taskId"},
		{"socket 相对路径", &BridgeMount{TaskID: "t", SocketHostPath: "run/a.sock", Token: tok}, "bridge.socketHostPath"},
		{"socket 未规范化", &BridgeMount{TaskID: "t", SocketHostPath: dir + "//a.sock", Token: tok}, "bridge.socketHostPath"},
		{"socket 不存在", &BridgeMount{TaskID: "t", SocketHostPath: filepath.Join(dir, "missing.sock"), Token: tok}, "bridge.socketHostPath"},
		{"socket 非 socket", &BridgeMount{TaskID: "t", SocketHostPath: regular, Token: tok}, "不是 unix socket"},
		{"token 为空", &BridgeMount{TaskID: "t", SocketHostPath: sock, Token: ""}, "bridge.token"},
		{"token 含空格", &BridgeMount{TaskID: "t", SocketHostPath: sock, Token: "tok with space"}, "bridge.token"},
		{"token 含换行", &BridgeMount{TaskID: "t", SocketHostPath: sock, Token: "tok\nline"}, "bridge.token"},
		{"token 过长", &BridgeMount{TaskID: "t", SocketHostPath: sock, Token: strings.Repeat("a", 257)}, "bridge.token"},
	}
	for _, tc := range cases {
		err := validateBridgeMount(tc.b)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err=%v，应包含 %q", tc.name, err, tc.want)
		}
		// 结构字段校验（init 解码路径）与完整校验一致地拒绝结构非法项。
		if tc.want != "bridge.socketHostPath 不可用" && tc.want != "不是 unix socket" && !strings.Contains(tc.want, "socket") {
			if ferr := validateBridgeFields(tc.b); ferr == nil || !strings.Contains(ferr.Error(), tc.want) {
				t.Errorf("%s: validateBridgeFields err=%v，应包含 %q", tc.name, ferr, tc.want)
			}
		}
	}
}

func TestNormalizeExecRequestBridge(t *testing.T) {
	base := t.TempDir()
	sha := strings.Repeat("ab", 32)
	rootfs := filepath.Join(base, "rootfs")
	if err := os.MkdirAll(filepath.Join(rootfs, sha), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultRuntimeConfig()
	cfg.DiskMode = DiskModeMeasure // 单元夹具不挂磁盘镜像（ADR-269 由 integration_diskimage_test.go 覆盖）
	cfg.Enabled = true
	cfg.RootfsDir = rootfs
	cfg.UsersDir = filepath.Join(base, "users")
	cfg.StagingDir = filepath.Join(cfg.UsersDir, ".staging")
	cfg.UIDRange = "100000-100010"
	cfg.DisableCgroup = true
	m, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	sockDir := filepath.Join(base, "bridge")
	if err := os.MkdirAll(sockDir, 0o711); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(sockDir, "task-1.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	req := ExecRequest{
		Session: Session{UserID: "u1", RuntimeID: "r1", BaseImage: sha, HostUID: 100001, HostGID: 100001},
		Command: []string{"/bin/true"},
		Bridge:  &BridgeMount{TaskID: "task-1", SocketHostPath: sock, Token: "tok-ok"},
	}
	got, err := m.normalizeExecRequest(req)
	if err != nil {
		t.Fatalf("带合法 bridge 的执行请求应通过校验: %v", err)
	}
	if got.Bridge == nil || got.Bridge.TaskID != "task-1" || got.Bridge.SocketHostPath != sock {
		t.Fatalf("normalize 后 bridge 丢失/被改写: %+v", got.Bridge)
	}
	// 无 bridge 调用（Exec）应保持空；initSpec 转换只对非 nil 生效。
	if initBridgeOf(nil) != nil {
		t.Error("nil bridge 不应生成 initSpec.bridge")
	}
	conv := initBridgeOf(got.Bridge)
	if conv == nil || conv.TaskID != "task-1" || conv.Token != "tok-ok" || conv.SocketHostPath != sock {
		t.Errorf("initBridgeOf 转换异常: %+v", conv)
	}
	if back := conv.toBridgeMount(); back == nil || back.TaskID != "task-1" || back.Token != "tok-ok" {
		t.Errorf("toBridgeMount 往返异常: %+v", back)
	}
	// 非法 bridge 在创建命名空间前被拒绝（缺 socket / 非法 taskId）。
	reqBad := req
	reqBad.Bridge = &BridgeMount{TaskID: "../x", SocketHostPath: sock, Token: "tok-ok"}
	if _, err := m.normalizeExecRequest(reqBad); err == nil || !strings.Contains(err.Error(), "bridge.taskId") {
		t.Errorf("非法 taskId 应被拒绝: %v", err)
	}
	reqBad = req
	reqBad.Bridge = &BridgeMount{TaskID: "task-1", SocketHostPath: filepath.Join(sockDir, "missing.sock"), Token: "tok-ok"}
	if _, err := m.normalizeExecRequest(reqBad); err == nil || !strings.Contains(err.Error(), "bridge.socketHostPath") {
		t.Errorf("缺失 socket 应被拒绝: %v", err)
	}
	// init 规格解码同样校验 bridge 字段（纵深防御：即使父进程被绕过也不接受非法桥参数）。
	rawSpec := initSpec{
		Version: 1, RootfsDir: rootfs, WorkspaceDir: filepath.Join(base, "ws"), UpperDir: filepath.Join(base, "up"),
		WorkDirHost: filepath.Join(base, "work"), RootMountDir: filepath.Join(base, "root"), Command: []string{"/bin/true"},
		WorkDir: "/mnt/workspace", Hostname: "zeokeel-sandbox", TmpfsMB: 64, HostUID: 100001, HostGID: 100001, SyncFD: 3, StatusFD: 4,
	}
	rawSpec.Bridge = &initBridgeSpec{TaskID: "../evil", SocketHostPath: sock, Token: "tok-ok"}
	enc, err := encodeInitSpec(rawSpec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeInitSpec(enc); err == nil || !strings.Contains(err.Error(), "bridge") {
		t.Errorf("init 解码应拒绝非法 bridge: %v", err)
	}
	rawSpec.Bridge = &initBridgeSpec{TaskID: "task-1", SocketHostPath: "relative.sock", Token: "tok-ok"}
	enc, _ = encodeInitSpec(rawSpec)
	if _, err := decodeInitSpec(enc); err == nil || !strings.Contains(err.Error(), "bridge") {
		t.Errorf("init 解码应拒绝相对 socket 路径: %v", err)
	}
	rawSpec.Bridge = &initBridgeSpec{TaskID: "task-1", SocketHostPath: sock, Token: "tok-ok"}
	enc, _ = encodeInitSpec(rawSpec)
	if _, err := decodeInitSpec(enc); err != nil {
		t.Errorf("init 解码应接受合法 bridge: %v", err)
	}
}

func TestWriteTokenFileInUserNS(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("需以 root（或 userns 内 uid 0）运行：WriteTokenFileInUserNS 校验属主为命名空间内 0")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteTokenFileInUserNS(context.Background(), dir, "token", "tok-userns"); err != nil {
		t.Fatalf("WriteTokenFileInUserNS 失败: %v", err)
	}
	path := filepath.Join(dir, "token")
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "tok-userns" {
		t.Fatalf("token 内容异常: %q err=%v", b, err)
	}
	st := statFileT(t, path)
	if st.Uid != 0 {
		t.Errorf("当前宿主 root 下属主应为 0，实际 %d", st.Uid)
	}
	if st.Mode&0o777 != 0o600 {
		t.Errorf("权限 = %o，期望 600", st.Mode&0o777)
	}
	// 覆盖写入（幂等重写，不保留旧内容）与参数校验。
	if err := WriteTokenFileInUserNS(context.Background(), dir, "token", "tok-new"); err != nil {
		t.Fatalf("重写 token 失败: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "tok-new" {
		t.Errorf("重写后内容 = %q", b)
	}
	for _, tc := range []struct {
		dir, name, token string
	}{
		{"", "token", "x"}, {"relative", "token", "x"}, {dir, "", "x"}, {dir, "../x", "x"}, {dir, "a/b", "x"}, {dir, "token", ""},
	} {
		if err := WriteTokenFileInUserNS(context.Background(), tc.dir, tc.name, tc.token); err == nil {
			t.Errorf("非法参数应失败: %+v", tc)
		}
	}
	// 状态管道测试用上下文占位（保持 context 导入一致性）。
	_ = context.Background()
	_ = time.Second
}
