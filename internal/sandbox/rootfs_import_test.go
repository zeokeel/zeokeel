package sandbox

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

type tarEntry struct {
	name     string
	typ      byte
	mode     int64
	body     string
	linkname string
	uid      int
}

func writeTestTar(t *testing.T, path string, gz bool, entries []tarEntry) string {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: e.mode, Linkname: e.linkname, Uid: e.uid, Gid: e.uid, ModTime: time.Unix(1795392000, 0)}
		if e.typ == tar.TypeReg {
			h.Size = int64(len(e.body))
		}
		if e.typ == tar.TypeChar {
			h.Devmajor, h.Devminor = 1, 3
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	if gz {
		var zb bytes.Buffer
		zw := gzip.NewWriter(&zb)
		if _, err := zw.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		data = zb.Bytes()
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func sampleRootfsEntries() []tarEntry {
	return []tarEntry{
		{name: "./", typ: tar.TypeDir, mode: 0o755},
		{name: "./usr/", typ: tar.TypeDir, mode: 0o700},
		{name: "./usr/bin/", typ: tar.TypeDir, mode: 0o775},
		{name: "./usr/bin/bash", typ: tar.TypeReg, mode: 0o700, body: "#!bash"},
		{name: "./usr/bin/su", typ: tar.TypeReg, mode: 0o4755, body: "su"},
		{name: "./usr/bin/sh", typ: tar.TypeLink, linkname: "./usr/bin/bash"},
		{name: "./bin", typ: tar.TypeSymlink, linkname: "usr/bin"},
		{name: "./etc/", typ: tar.TypeDir, mode: 0o755},
		{name: "./etc/shadow", typ: tar.TypeReg, mode: 0o640, body: "secret", uid: 42},
		{name: "./etc/zeokeel-rootfs-release", typ: tar.TypeReg, mode: 0o644, body: "ZEOKEEL_ROOTFS_VERSION=20261215\nNODE_VERSION=26.15.0\nPACKAGES=\"bash curl\"\n"},
		{name: "./dev/", typ: tar.TypeDir, mode: 0o755},
		{name: "./dev/null", typ: tar.TypeChar, mode: 0o666},
		{name: "./tmp/", typ: tar.TypeDir, mode: 0o1777},
	}
}

func modeOf(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
}

func TestImportRootfsNormalizesAndRecords(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	rootfsDir := filepath.Join(dir, "rootfs")
	tarPath := filepath.Join(dir, "zeokeel-rootfs-20261215.tar")
	digest := writeTestTar(t, tarPath, false, sampleRootfsEntries())
	now := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)

	img, err := ImportRootfs(context.Background(), RootfsImportOptions{RootfsDir: rootfsDir, TarPath: tarPath, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if img.Digest != digest || img.Dir != filepath.Join(rootfsDir, digest) || img.AlreadyImported {
		t.Fatalf("导入结果异常: %+v（期望摘要 %s）", img, digest)
	}
	base := img.Dir
	if got := modeOf(t, base); got != 0o755 {
		t.Errorf("镜像根目录权限 = %v，期望 0755", got)
	}
	for rel, want := range map[string]os.FileMode{
		"usr": 0o755, "usr/bin": 0o755, "tmp": 0o755,
		"usr/bin/bash": 0o755, "usr/bin/su": 0o755, "etc/shadow": 0o644,
	} {
		if got := modeOf(t, filepath.Join(base, rel)); got != want {
			t.Errorf("%s 权限 = %v，期望 %v", rel, got, want)
		}
	}
	if os.Geteuid() == 0 {
		fi, _ := os.Lstat(filepath.Join(base, "etc/shadow"))
		if st := fi.Sys().(*syscall.Stat_t); st.Uid != 0 || st.Gid != 0 {
			t.Errorf("属主应归一为 0:0，实际 %d:%d", st.Uid, st.Gid)
		}
	}
	if target, err := os.Readlink(filepath.Join(base, "bin")); err != nil || target != "usr/bin" {
		t.Errorf("符号链接应原样保留: %q %v", target, err)
	}
	if b, err := os.ReadFile(filepath.Join(base, "usr/bin/sh")); err != nil || string(b) != "#!bash" {
		t.Errorf("硬链接内容异常: %q %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(base, "dev/null")); !os.IsNotExist(err) {
		t.Errorf("设备文件应被跳过: %v", err)
	}
	if img.Skipped != 1 {
		t.Errorf("Skipped = %d，期望 1", img.Skipped)
	}
	if img.Release["NODE_VERSION"] != "26.15.0" || img.Release["PACKAGES"] != "bash curl" {
		t.Errorf("发布信息解析异常: %v", img.Release)
	}
	if strings.Join(img.Missing, ",") != "python3,node,zeokeel-call,officecli,soffice,tesseract" {
		t.Errorf("Missing = %v，期望 python3,node,zeokeel-call,officecli,soffice,tesseract（bash 经 bin→usr/bin 可解析；办公工具 ADR-458）", img.Missing)
	}
	if !img.ImportedAt.Equal(now) || img.Source != "zeokeel-rootfs-20261215.tar" || img.SizeBytes <= 0 {
		t.Errorf("导入记录异常: %+v", img)
	}
	// 导入记录不在镜像目录内（沙箱不可见），且不会被识别为镜像目录。
	if _, err := os.Stat(filepath.Join(rootfsDir, ".imports", digest+".json")); err != nil {
		t.Errorf("缺少导入记录: %v", err)
	}
	entries, _ := os.ReadDir(rootfsDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".import-") {
			t.Errorf("不应残留临时目录: %s", e.Name())
		}
	}

	list, err := ListRootfs(rootfsDir)
	if err != nil || len(list) != 1 || list[0].Digest != digest || !list[0].ImportedAt.Equal(now) || list[0].Release["NODE_VERSION"] != "26.15.0" {
		t.Fatalf("ListRootfs 异常: %+v %v", list, err)
	}

	again, err := ImportRootfs(context.Background(), RootfsImportOptions{RootfsDir: rootfsDir, TarPath: tarPath})
	if err != nil || !again.AlreadyImported || again.Digest != digest {
		t.Errorf("重复导入应提示已导入: %+v %v", again, err)
	}
}

func TestImportRootfsGzip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tarPath := filepath.Join(dir, "r.tar.gz")
	digest := writeTestTar(t, tarPath, true, sampleRootfsEntries())
	img, err := ImportRootfs(context.Background(), RootfsImportOptions{RootfsDir: filepath.Join(dir, "rootfs"), TarPath: tarPath})
	if err != nil || img.Digest != digest {
		t.Fatalf("gzip 导入失败: %+v %v", img, err)
	}
	if _, err := os.Stat(filepath.Join(img.Dir, "usr/bin/bash")); err != nil {
		t.Errorf("gzip 内容未解出: %v", err)
	}
}

func TestImportRootfsRejectsEscapes(t *testing.T) {
	t.Parallel()
	cases := map[string][]tarEntry{
		"路径穿越": {
			{name: "./ok", typ: tar.TypeReg, mode: 0o644, body: "x"},
			{name: "../evil", typ: tar.TypeReg, mode: 0o644, body: "x"},
		},
		"经符号链接写出": {
			{name: "./link", typ: tar.TypeSymlink, linkname: "../../outside"},
			{name: "./link/f", typ: tar.TypeReg, mode: 0o644, body: "x"},
		},
		"硬链接指向外部": {
			{name: "./h", typ: tar.TypeLink, linkname: "../../outside/f"},
		},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			outside := filepath.Join(dir, "outside")
			if err := os.MkdirAll(outside, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(outside, "f"), []byte("host"), 0o644); err != nil {
				t.Fatal(err)
			}
			rootfsDir := filepath.Join(dir, "a", "rootfs")
			tarPath := filepath.Join(dir, "bad.tar")
			digest := writeTestTar(t, tarPath, false, entries)
			_, err := ImportRootfs(context.Background(), RootfsImportOptions{RootfsDir: rootfsDir, TarPath: tarPath})
			if err == nil || !errors.Is(err, ErrRootfsInvalid) {
				t.Fatalf("应拒绝并返回 ErrRootfsInvalid，实际 %v", err)
			}
			if _, err := os.Stat(filepath.Join(rootfsDir, digest)); !os.IsNotExist(err) {
				t.Errorf("失败时不应留下镜像目录: %v", err)
			}
			if _, err := os.Stat(filepath.Join(outside, "link", "f")); err == nil {
				t.Error("不得写到 rootfs 之外")
			}
			if _, err := os.Stat(filepath.Join(dir, "a", "f")); err == nil {
				t.Error("不得写到 rootfs 之外")
			}
			entries, _ := os.ReadDir(rootfsDir)
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".import-") {
					t.Errorf("失败后不应残留临时目录: %s", e.Name())
				}
			}
		})
	}
}

func TestImportRootfsMissingFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, err := ImportRootfs(context.Background(), RootfsImportOptions{RootfsDir: filepath.Join(dir, "rootfs"), TarPath: filepath.Join(dir, "nope.tar")})
	if err == nil {
		t.Fatal("文件不存在应报错")
	}
}

func TestListRootfsIgnoresNonImages(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	digest := strings.Repeat("a", 64)
	for _, d := range []string{digest, "not-a-digest", ".imports", ".import-x"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	list, err := ListRootfs(dir)
	if err != nil || len(list) != 1 || list[0].Digest != digest {
		t.Fatalf("只应列出 64 位摘要目录: %+v %v", list, err)
	}
	// 手工解压（无导入记录）的镜像也能列出，并报告缺失的必需工具。
	if strings.Join(list[0].Missing, ",") != "bash,python3,node,zeokeel-call,officecli,soffice,tesseract" {
		t.Errorf("Missing = %v", list[0].Missing)
	}
	if empty, err := ListRootfs(filepath.Join(dir, "absent")); err != nil || len(empty) != 0 {
		t.Errorf("目录不存在应返回空列表: %v %v", empty, err)
	}
}
