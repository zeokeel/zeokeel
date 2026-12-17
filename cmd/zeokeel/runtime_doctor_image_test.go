package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 交付闭合（评审 #4/#7）：doctor 能指出「镜像形态不对 / AppArmor 拦截挂载 / 用户目录不可穿越」并给出业务化处置。

func TestCheckRuntimeImageVariant(t *testing.T) {
	state, detail := checkRuntimeImageVariant(65532)
	if state != "error" || !strings.Contains(detail, "-sandbox") || !strings.Contains(detail, "docker-compose.sandbox.yaml") {
		t.Fatalf("nonroot 镜像应报错并指向 sandbox 镜像与编排：%s %s", state, detail)
	}
	if state, _ := checkRuntimeImageVariant(0); state != "ok" {
		t.Fatalf("root 启动应通过，实际 %s", state)
	}
}

func TestCheckRuntimeAppArmor(t *testing.T) {
	cases := map[string]string{
		"docker-default (enforce)\n":          "error",
		"cri-containerd.apparmor.d (enforce)": "error",
		"unconfined\n":                        "ok",
		"":                                    "ok", // 无 AppArmor
		"docker-default (complain)":           "ok",
	}
	for in, want := range cases {
		state, detail := checkRuntimeAppArmor(in)
		if state != want {
			t.Errorf("%q: state=%s want %s (%s)", in, state, want, detail)
		}
		if want == "error" && !strings.Contains(detail, "apparmor=unconfined") {
			t.Errorf("%q: 处置应给出 apparmor=unconfined: %s", in, detail)
		}
	}
}

func TestCheckRuntimeUsersTraversable(t *testing.T) {
	base := runtimeTraversableDir(t)
	ok := filepath.Join(base, "ok", "users")
	if err := os.MkdirAll(ok, 0o755); err != nil {
		t.Fatal(err)
	}
	if state, _ := checkRuntimeUsersTraversable(ok); state != "ok" {
		t.Fatalf("可穿越目录应通过")
	}
	// 尚不存在的目录：检查最近的已存在祖先
	if state, _ := checkRuntimeUsersTraversable(filepath.Join(ok, "not-yet")); state != "ok" {
		t.Fatalf("不存在但祖先可穿越应通过")
	}
	closed := filepath.Join(base, "closed")
	if err := os.MkdirAll(filepath.Join(closed, "users"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(closed, 0o700); err != nil {
		t.Fatal(err)
	}
	state, detail := checkRuntimeUsersTraversable(filepath.Join(closed, "users"))
	if state != "error" || !strings.Contains(detail, closed) {
		t.Fatalf("祖先 0700 应报错并指出目录：%s %s", state, detail)
	}
}
