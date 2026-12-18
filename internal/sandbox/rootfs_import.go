package sandbox

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// 沙箱根文件系统（rootfs）发布物的离线导入与清点（第 20.9.1 节、ADR-225）。
//
// rootfs 是平台发布的普通 tar（zeokeel-rootfs-<日期>.tar）。导入流程：
//  1. 计算整个文件的 sha256（即镜像目录名与 runtime.base_image 值）；已存在则直接返回 AlreadyImported；
//  2. 在 <RootfsDir>/.import-* 临时目录内用 os.Root 解压：拒绝 ".." 与经符号链接写出 rootfs 的条目，
//     跳过设备 / FIFO / socket（沙箱 nodev，userns 内也不可用）；
//  3. 权限归一（满足 README「rootfs lower 属主限制」）：属主 root（以 root 运行时）、目录 0755、
//     普通文件去 setuid/setgid/sticky 与组/他人写，所有人可读，属主可执行则所有人可执行；
//  4. 写导入记录 <RootfsDir>/.imports/<sha>.json（不在镜像目录内，沙箱不可见），再原子改名为 <RootfsDir>/<sha>。

// ErrRootfsInvalid 表示 rootfs 包内容不安全或格式非法（路径穿越、经符号链接写出、损坏的 tar 等）。
var ErrRootfsInvalid = errors.New("rootfs 包内容非法")

// RootfsReleaseFile 是构建脚本写入 rootfs 的版本说明（KEY=VALUE）。
const RootfsReleaseFile = "etc/zeokeel-rootfs-release"

const rootfsImportsDir = ".imports"

var rootfsDigestRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// rootfsEssentials 是沙箱必需工具（业务名 → 候选路径，任一存在即可）；顺序即报告顺序。
var rootfsEssentials = []struct {
	name  string
	paths []string
}{
	{"bash", []string{"bin/bash", "usr/bin/bash"}},
	{"python3", []string{"usr/bin/python3", "usr/local/bin/python3"}},
	{"node", []string{"usr/local/bin/node", "usr/bin/node"}},
	{"zeokeel-call", []string{"usr/local/bin/zeokeel-call"}},
	// 办公工具（ADR-458）：读写 Office 文档、导出 PDF、OCR。
	{"officecli", []string{"usr/local/bin/officecli"}},
	{"soffice", []string{"usr/bin/soffice", "usr/lib/libreoffice/program/soffice"}},
	{"tesseract", []string{"usr/bin/tesseract"}},
}

// RootfsImportOptions 是一次导入的参数。
type RootfsImportOptions struct {
	RootfsDir string           // runtime.rootfs_dir
	TarPath   string           // 发布物路径（.tar 或 .tar.gz）
	Now       func() time.Time // 测试注入；默认 time.Now
}

// RootfsImage 描述一个已导入（或手工解压）的基础镜像。
type RootfsImage struct {
	Digest          string            `json:"digest"`
	Dir             string            `json:"-"`
	Source          string            `json:"source,omitempty"`    // 导入时的文件名
	SizeBytes       int64             `json:"sizeBytes,omitempty"` // 发布物文件大小
	Entries         int               `json:"entries,omitempty"`   // 解出的条目数
	Skipped         int               `json:"skipped,omitempty"`   // 跳过的设备/FIFO/socket 数
	ImportedAt      time.Time         `json:"importedAt,omitzero"` // 导入时间（手工解压的为零值）
	Release         map[string]string `json:"-"`                   // /etc/zeokeel-rootfs-release
	Missing         []string          `json:"-"`                   // 缺失的必需工具（业务名）
	AlreadyImported bool              `json:"-"`                   // 本次导入前已存在
}

// ImportRootfs 导入 rootfs 发布物到 RootfsDir/<sha256>/。
func ImportRootfs(ctx context.Context, opts RootfsImportOptions) (RootfsImage, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	if opts.RootfsDir == "" || !filepath.IsAbs(opts.RootfsDir) {
		return RootfsImage{}, fmt.Errorf("rootfs 目录必须为绝对路径：%q", opts.RootfsDir)
	}
	digest, size, err := fileSHA256(ctx, opts.TarPath)
	if err != nil {
		return RootfsImage{}, err
	}
	final := filepath.Join(opts.RootfsDir, digest)
	if fi, err := os.Lstat(final); err == nil && fi.IsDir() {
		img, ierr := InspectRootfs(opts.RootfsDir, digest)
		if ierr != nil {
			return RootfsImage{}, ierr
		}
		img.AlreadyImported = true
		return img, nil
	}
	if err := ensureRootfsDir(opts.RootfsDir); err != nil {
		return RootfsImage{}, err
	}
	tmp, err := os.MkdirTemp(opts.RootfsDir, ".import-")
	if err != nil {
		return RootfsImage{}, fmt.Errorf("创建导入临时目录失败: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(tmp)
		}
	}()
	entries, skipped, err := extractRootfsTar(ctx, opts.TarPath, tmp)
	if err != nil {
		return RootfsImage{}, err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return RootfsImage{}, fmt.Errorf("设置镜像目录权限失败: %w", err)
	}
	if os.Geteuid() == 0 {
		if err := os.Lchown(tmp, 0, 0); err != nil {
			return RootfsImage{}, fmt.Errorf("设置镜像目录属主失败: %w", err)
		}
	}
	rec := RootfsImage{
		Digest: digest, Source: filepath.Base(opts.TarPath), SizeBytes: size,
		Entries: entries, Skipped: skipped, ImportedAt: now().UTC(),
	}
	if err := writeRootfsRecord(opts.RootfsDir, rec); err != nil {
		return RootfsImage{}, err
	}
	if err := os.Rename(tmp, final); err != nil {
		if fi, serr := os.Lstat(final); serr == nil && fi.IsDir() { // 并发导入同一包：以先完成者为准
			img, ierr := InspectRootfs(opts.RootfsDir, digest)
			img.AlreadyImported = true
			return img, ierr
		}
		return RootfsImage{}, fmt.Errorf("启用镜像目录失败: %w", err)
	}
	ok = true
	return InspectRootfs(opts.RootfsDir, digest)
}

// ListRootfs 列出 RootfsDir 下全部镜像（64 位摘要目录），按导入时间倒序、摘要升序；目录不存在时返回空。
func ListRootfs(rootfsDir string) ([]RootfsImage, error) {
	entries, err := os.ReadDir(rootfsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取 rootfs 目录 %q 失败: %w", rootfsDir, err)
	}
	var out []RootfsImage
	for _, e := range entries {
		if !e.IsDir() || !rootfsDigestRe.MatchString(e.Name()) {
			continue
		}
		img, err := InspectRootfs(rootfsDir, e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, img)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].ImportedAt.Equal(out[j].ImportedAt) {
			return out[i].ImportedAt.After(out[j].ImportedAt)
		}
		return out[i].Digest < out[j].Digest
	})
	return out, nil
}

// InspectRootfs 读取一个镜像的导入记录、版本说明与必需工具缺失情况。
func InspectRootfs(rootfsDir, digest string) (RootfsImage, error) {
	if !rootfsDigestRe.MatchString(digest) {
		return RootfsImage{}, fmt.Errorf("基础镜像摘要必须为 64 位小写十六进制：%q", digest)
	}
	img := RootfsImage{Digest: digest}
	if b, err := os.ReadFile(filepath.Join(rootfsDir, rootfsImportsDir, digest+".json")); err == nil {
		_ = json.Unmarshal(b, &img) // 记录损坏时按手工解压处理
		img.Digest = digest
	}
	img.Dir = filepath.Join(rootfsDir, digest)
	root, err := os.OpenRoot(img.Dir)
	if err != nil {
		return RootfsImage{}, fmt.Errorf("打开基础镜像 %s 失败: %w", digest, err)
	}
	defer root.Close()
	img.Release = readRootfsRelease(root)
	for _, ess := range rootfsEssentials {
		found := false
		for _, p := range ess.paths {
			if fi, err := root.Stat(p); err == nil && fi.Mode().IsRegular() {
				found = true
				break
			}
		}
		if !found {
			img.Missing = append(img.Missing, ess.name)
		}
	}
	return img, nil
}

func readRootfsRelease(root *os.Root) map[string]string {
	f, err := root.Open(RootfsReleaseFile)
	if err != nil {
		return nil
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(io.LimitReader(f, 64<<10))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		out[strings.TrimSpace(k)] = v
	}
	return out
}

func ensureRootfsDir(dir string) error {
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建 rootfs 目录 %q 失败: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return fmt.Errorf("设置 rootfs 目录权限失败: %w", err)
	}
	return nil
}

func writeRootfsRecord(rootfsDir string, rec RootfsImage) error {
	dir := filepath.Join(rootfsDir, rootfsImportsDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建导入记录目录失败: %w", err)
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("编码导入记录失败: %w", err)
	}
	p := filepath.Join(dir, rec.Digest+".json")
	if err := os.WriteFile(p+".tmp", append(b, '\n'), 0o644); err != nil {
		return fmt.Errorf("写导入记录失败: %w", err)
	}
	if err := os.Rename(p+".tmp", p); err != nil {
		return fmt.Errorf("写导入记录失败: %w", err)
	}
	return nil
}

func fileSHA256(ctx context.Context, p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, fmt.Errorf("打开 rootfs 包失败: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, ctxReader{ctx: ctx, r: f})
	if err != nil {
		return "", 0, fmt.Errorf("计算 rootfs 包 sha256 失败: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// openRootfsTar 打开 tar 或 gzip 压缩的 tar（按魔数识别）。
func openRootfsTar(ctx context.Context, p string) (*tar.Reader, func(), error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, nil, fmt.Errorf("打开 rootfs 包失败: %w", err)
	}
	br := bufio.NewReaderSize(ctxReader{ctx: ctx, r: f}, 1<<20)
	magic, _ := br.Peek(2)
	var r io.Reader = br
	closeFn := func() { _ = f.Close() }
	if len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		zr, err := gzip.NewReader(br)
		if err != nil {
			closeFn()
			return nil, nil, fmt.Errorf("%w：gzip 头损坏: %v", ErrRootfsInvalid, err)
		}
		r = zr
		closeFn = func() { _ = zr.Close(); _ = f.Close() }
	}
	return tar.NewReader(r), closeFn, nil
}

// cleanTarName 把 tar 条目名规范为 rootfs 内相对路径；"." 表示根；含 ".." 段视为非法。
func cleanTarName(name string) (string, error) {
	n := strings.TrimLeft(name, "/")
	for _, seg := range strings.Split(n, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w：条目 %q 含 \"..\"（路径穿越）", ErrRootfsInvalid, name)
		}
	}
	n = path.Clean("/" + n)
	if n == "/" {
		return ".", nil
	}
	return n[1:], nil
}

// rootfsFileMode 计算普通文件归一后的权限：去 setuid/setgid/sticky 与组/他人写，所有人可读，属主可执行则所有人可执行。
func rootfsFileMode(m int64) os.FileMode {
	perm := os.FileMode(m) & 0o755
	perm |= 0o444
	if m&0o100 != 0 {
		perm |= 0o111
	}
	return perm
}

func escapeErr(name string, err error) error {
	if err != nil && strings.Contains(err.Error(), "escapes") {
		return fmt.Errorf("%w：条目 %q 经符号链接指向 rootfs 之外", ErrRootfsInvalid, name)
	}
	return fmt.Errorf("解压条目 %q 失败: %w", name, err)
}

func extractRootfsTar(ctx context.Context, tarPath, dest string) (entries, skipped int, err error) {
	tr, closeFn, err := openRootfsTar(ctx, tarPath)
	if err != nil {
		return 0, 0, err
	}
	defer closeFn()
	root, err := os.OpenRoot(dest)
	if err != nil {
		return 0, 0, fmt.Errorf("打开导入临时目录失败: %w", err)
	}
	defer root.Close()
	asRoot := os.Geteuid() == 0
	chown := func(name string) error {
		if !asRoot {
			return nil
		}
		if err := root.Lchown(name, 0, 0); err != nil {
			return escapeErr(name, err)
		}
		return nil
	}
	for {
		if err := ctx.Err(); err != nil {
			return entries, skipped, err
		}
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return entries, skipped, fmt.Errorf("%w：读取 tar 失败: %v", ErrRootfsInvalid, err)
		}
		name, err := cleanTarName(h.Name)
		if err != nil {
			return entries, skipped, err
		}
		if name == "." {
			continue
		}
		if parent := path.Dir(name); parent != "." {
			if err := root.MkdirAll(parent, 0o755); err != nil {
				return entries, skipped, escapeErr(name, err)
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.Mkdir(name, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
				return entries, skipped, escapeErr(name, err)
			}
			if err := root.Chmod(name, 0o755); err != nil {
				return entries, skipped, escapeErr(name, err)
			}
		case tar.TypeReg:
			_ = root.Remove(name) // 同名条目以后出现者为准
			f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return entries, skipped, escapeErr(name, err)
			}
			_, cerr := io.Copy(f, tr)
			if err := f.Close(); cerr == nil {
				cerr = err
			}
			if cerr != nil {
				return entries, skipped, fmt.Errorf("写入 %q 失败: %w", name, cerr)
			}
			if err := root.Chmod(name, rootfsFileMode(h.Mode)); err != nil {
				return entries, skipped, escapeErr(name, err)
			}
			if !h.ModTime.IsZero() {
				_ = root.Chtimes(name, h.ModTime, h.ModTime)
			}
		case tar.TypeSymlink:
			_ = root.Remove(name)
			if err := root.Symlink(h.Linkname, name); err != nil {
				return entries, skipped, escapeErr(name, err)
			}
		case tar.TypeLink:
			target, err := cleanTarName(h.Linkname)
			if err != nil || target == "." {
				return entries, skipped, fmt.Errorf("%w：硬链接 %q → %q 非法", ErrRootfsInvalid, h.Name, h.Linkname)
			}
			_ = root.Remove(name)
			if err := root.Link(target, name); err != nil {
				return entries, skipped, escapeErr(name, err)
			}
		case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			skipped++
			continue
		default:
			// pax 全局头等元数据条目无需落盘
			continue
		}
		if err := chown(name); err != nil {
			return entries, skipped, err
		}
		entries++
	}
	return entries, skipped, nil
}
