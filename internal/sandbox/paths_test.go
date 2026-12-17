package sandbox

import (
	"path/filepath"
	"strings"
	"testing"
)

func testSession() Session {
	return Session{
		UserID:    "6f1c2a8e-3b1d-4c1a-9f0e-2a7b5c8d9e01",
		RuntimeID: "9a0b1c2d-3e4f-4a5b-8c6d-7e8f9a0b1c2d",
		BaseImage: strings.Repeat("ab", 32),
	}
}

func TestLayoutSessionPaths(t *testing.T) {
	t.Parallel()
	l := Layout{RootfsDir: "/var/lib/zeokeel/rootfs", UsersDir: "/var/lib/zeokeel/users"}
	s := testSession()
	p, err := l.SessionPaths(s)
	if err != nil {
		t.Fatalf("SessionPaths 返回错误: %v", err)
	}
	if p.RootfsDir != "/var/lib/zeokeel/rootfs/"+s.BaseImage {
		t.Errorf("RootfsDir = %q", p.RootfsDir)
	}
	if p.UserDir != "/var/lib/zeokeel/users/"+s.UserID {
		t.Errorf("UserDir = %q", p.UserDir)
	}
	if p.WorkspaceDir != "/var/lib/zeokeel/users/"+s.UserID+"/workspace" {
		t.Errorf("WorkspaceDir = %q", p.WorkspaceDir)
	}
	if p.SessionDir != "/var/lib/zeokeel/users/"+s.UserID+"/sessions/"+s.RuntimeID {
		t.Errorf("SessionDir = %q", p.SessionDir)
	}
	if p.UpperDir != p.SessionDir+"/upper" {
		t.Errorf("UpperDir = %q", p.UpperDir)
	}
	// 会话目录都在用户目录下，upper 在会话目录下
	for _, q := range []string{p.WorkspaceDir, p.SessionDir, p.UpperDir} {
		if !strings.HasPrefix(q, l.UsersDir+"/") {
			t.Errorf("路径 %q 越出 users 目录", q)
		}
	}
}

func TestSessionPathsRejectsEscape(t *testing.T) {
	t.Parallel()
	l := Layout{RootfsDir: "/var/lib/zeokeel/rootfs", UsersDir: "/var/lib/zeokeel/users"}
	base := testSession()
	badUsers := []string{"", ".", "..", "../etc", "a/b", "a b", "-lead", "a\x00b", strings.Repeat("a", 65), "用户"}
	for _, u := range badUsers {
		s := base
		s.UserID = u
		if _, err := l.SessionPaths(s); err == nil {
			t.Errorf("非法 userID %q 应被拒绝", u)
		}
	}
	badRT := []string{"", ".", "..", "a/b", "a b", "a\\b", strings.Repeat("a", 65), "a\x00b"}
	for _, r := range badRT {
		s := base
		s.RuntimeID = r
		if _, err := l.SessionPaths(s); err == nil {
			t.Errorf("非法 runtimeID %q 应被拒绝", r)
		}
	}
	badImages := []string{"", "abc", strings.Repeat("A", 64), strings.Repeat("g", 64), "../" + strings.Repeat("a", 61), strings.Repeat("a", 63), strings.Repeat("a", 65)}
	for _, img := range badImages {
		s := base
		s.BaseImage = img
		if _, err := l.SessionPaths(s); err == nil {
			t.Errorf("非法 baseImage %q 应被拒绝", img)
		}
	}
	if _, err := l.RootfsPath("../x"); err == nil {
		t.Error("RootfsPath 应拒绝路径穿越")
	}
}

func TestExecDirs(t *testing.T) {
	t.Parallel()
	l := Layout{RootfsDir: "/r", UsersDir: "/u"}
	s := testSession()
	p, err := l.SessionPaths(s)
	if err != nil {
		t.Fatal(err)
	}
	root, work, err := p.ExecDirs("exec01")
	if err != nil {
		t.Fatalf("ExecDirs 返回错误: %v", err)
	}
	wantBase := filepath.Join(p.SessionDir, "exec-exec01")
	if root != filepath.Join(wantBase, "root") || work != filepath.Join(wantBase, "work") {
		t.Fatalf("ExecDirs = %q, %q", root, work)
	}
	for _, bad := range []string{"", "..", "a/b", "a b", "x\x00y"} {
		if _, _, err := p.ExecDirs(bad); err == nil {
			t.Errorf("非法 execID %q 应被拒绝", bad)
		}
	}
}

func TestSafeJoin(t *testing.T) {
	t.Parallel()
	got, err := safeJoin("/base", "a", "b")
	if err != nil || got != "/base/a/b" {
		t.Fatalf("safeJoin = %q, %v", got, err)
	}
	for _, bad := range [][]string{{".."}, {"a", "..", ".."}, {"/abs"}, {"a/../../b"}, {"a\x00b"}} {
		if _, err := safeJoin("/base", bad...); err == nil {
			t.Errorf("safeJoin(/base, %q) 应拒绝", bad)
		}
	}
	// 相对 base 拒绝
	if _, err := safeJoin("relative", "a"); err == nil {
		t.Error("相对 base 应被拒绝")
	}
}

func TestValidateHostname(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"zeokeel-sandbox", "a", "abc-123.example"} {
		if err := validateHostname(ok); err != nil {
			t.Errorf("合法主机名 %q 被拒绝: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-a", "a b", "a/b", strings.Repeat("a", 64), "a\x00b", "A"} {
		if err := validateHostname(bad); err == nil {
			t.Errorf("非法主机名 %q 应被拒绝", bad)
		}
	}
}
