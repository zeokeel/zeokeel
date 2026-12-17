package platform

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
	"unicode/utf8"
)

// edit_file / write_file（第 21.8.7 节，ADR-312）：只写员工工作区；先读后改；原子替换；返回统一差异。

const (
	agentWriteMaxBytes    = 2 << 20
	agentEditMaxBytes     = 10 << 20
	agentDiffMaxLines     = 200
	agentDiffContext      = 2
	agentDiffLCSMaxCells  = 4_000_000
	agentEditOldTextLimit = 1 << 20
)

type agentEditFileIn struct {
	Path       string `json:"path"`
	OldText    string `json:"old_text"`
	NewText    string `json:"new_text"`
	ReplaceAll bool   `json:"replace_all,omitempty"`
}

type agentWriteFileIn struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// agentFileChange 是一次写入的结果。
type agentFileChange struct {
	Path     string `json:"path"`
	Created  bool   `json:"created,omitempty"`
	Replaced int    `json:"replaced,omitempty"`
	Bytes    int64  `json:"bytes"`
	Added    int    `json:"added"`
	Removed  int    `json:"removed"`
	Diff     string `json:"diff,omitempty"`

	rel    string
	fstamp *agentFileStamp
}

func (c agentFileChange) stamp() *agentFileStamp { return c.fstamp }

func errAgentNeedRead(rel string) error {
	return agentFileErrf("need_read", "修改前请先用 read_file 读取该文件（%s），确认当前内容后再改", agentDisplayPath(rel))
}

func agentCheckStamp(rel string, fi fs.FileInfo, known *agentFileStamp) error {
	if known == nil || known.Path != rel {
		return errAgentNeedRead(rel)
	}
	if !known.matches(fi) {
		return agentFileErrf("stale", "文件在读取后被修改过（%s），请重新用 read_file 读取后再改", agentDisplayPath(rel))
	}
	return nil
}

func agentEditFile(ctx context.Context, dir string, in agentEditFileIn, known *agentFileStamp) (agentFileChange, error) {
	rel, err := agentWorkspaceRel(in.Path)
	if err != nil {
		return agentFileChange{}, err
	}
	if in.OldText == "" {
		return agentFileChange{}, agentFileErrf("invalid_input", "old_text 不能为空（新建或整体覆盖文件请用 write_file）")
	}
	if in.OldText == in.NewText {
		return agentFileChange{}, agentFileErrf("invalid_input", "old_text 与 new_text 相同，无需修改")
	}
	if len(in.OldText) > agentEditOldTextLimit || len(in.NewText) > agentWriteMaxBytes {
		return agentFileChange{}, agentFileErrf("invalid_input", "替换内容过长，请改用 write_file 整体写入")
	}
	root, err := agentOpenWorkspace(dir)
	if err != nil {
		return agentFileChange{}, err
	}
	defer root.Close()
	f, fi, err := agentOpenRegular(root, rel)
	if err != nil {
		return agentFileChange{}, err
	}
	if err := agentCheckStamp(rel, fi, known); err != nil {
		_ = f.Close()
		return agentFileChange{}, err
	}
	if fi.Size() > agentEditMaxBytes {
		_ = f.Close()
		return agentFileChange{}, agentFileErrf("too_large", "文件超过 %s，请用 bash 处理", agentFormatSize(agentEditMaxBytes))
	}
	data, err := io.ReadAll(io.LimitReader(f, agentEditMaxBytes+1))
	_ = f.Close()
	if err != nil {
		return agentFileChange{}, fmt.Errorf("读取文件: %w", err)
	}
	bom := []byte{}
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		bom, data = data[:3], data[3:]
	}
	if !utf8.Valid(data) {
		return agentFileChange{}, agentFileErrf("not_utf8", "只能修改 UTF-8 文本文件；其他编码请用 bash 处理")
	}
	old := string(data)
	n := strings.Count(old, in.OldText)
	switch {
	case n == 0:
		return agentFileChange{}, agentFileErrf("no_match", "没有找到要替换的内容；old_text 必须与文件内容完全一致（包括空格、缩进与换行），可先用 read_file 或 search_files 确认")
	case n > 1 && !in.ReplaceAll:
		return agentFileChange{}, agentFileErrf("multiple_matches", "找到 %d 处匹配；请在 old_text 中包含更多上下文使其唯一，或设置 replace_all=true 全部替换", n)
	}
	var updated string
	if in.ReplaceAll {
		updated = strings.ReplaceAll(old, in.OldText, in.NewText)
	} else {
		updated = strings.Replace(old, in.OldText, in.NewText, 1)
		n = 1
	}
	nfi, err := agentAtomicWrite(ctx, root, rel, append(append([]byte{}, bom...), updated...), fi.Mode().Perm())
	if err != nil {
		return agentFileChange{}, err
	}
	diff, added, removed := agentUnifiedDiff(rel, old, updated)
	return agentFileChange{Path: agentDisplayPath(rel), Replaced: n, Bytes: nfi.Size(), Added: added, Removed: removed, Diff: diff,
		rel: rel, fstamp: newAgentFileStamp(rel, nfi)}, nil
}

func agentWriteFile(ctx context.Context, dir string, in agentWriteFileIn, known *agentFileStamp) (agentFileChange, error) {
	rel, err := agentWorkspaceRel(in.Path)
	if err != nil {
		return agentFileChange{}, err
	}
	if rel == "." || strings.TrimSpace(in.Path) == "" {
		return agentFileChange{}, agentFileErrf("invalid_input", "需要文件路径 path")
	}
	if len(in.Content) > agentWriteMaxBytes {
		return agentFileChange{}, agentFileErrf("too_large", "内容超过 %s，请分多个文件或用 bash 生成", agentFormatSize(agentWriteMaxBytes))
	}
	if err := ensureWorkspaceDir(dir); err != nil {
		return agentFileChange{}, err
	}
	root, err := agentOpenWorkspace(dir)
	if err != nil {
		return agentFileChange{}, err
	}
	defer root.Close()
	uid, gid := workspaceOwner(root)
	if parent := path.Dir(rel); parent != "." {
		if err := agentEnsureDirs(root, parent, uid, gid); err != nil {
			return agentFileChange{}, err
		}
	}
	old := ""
	created := false
	perm := fs.FileMode(0o600)
	fi, err := agentLstatChain(root, rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		created = true
	case err != nil:
		return agentFileChange{}, err
	case fi.IsDir():
		return agentFileChange{}, agentFileErrf("is_dir", "%s 是目录，不能写入", agentDisplayPath(rel))
	case !fi.Mode().IsRegular():
		return agentFileChange{}, agentFileErrf("not_regular", "%s 不是普通文件", agentDisplayPath(rel))
	default:
		if err := agentCheckStamp(rel, fi, known); err != nil {
			return agentFileChange{}, err
		}
		perm = fi.Mode().Perm()
		if fi.Size() <= agentEditMaxBytes {
			if f, _, err := agentOpenRegular(root, rel); err == nil {
				b, _ := io.ReadAll(io.LimitReader(f, agentEditMaxBytes))
				_ = f.Close()
				if utf8.Valid(b) {
					old = string(b)
				}
			}
		}
	}
	nfi, err := agentAtomicWrite(ctx, root, rel, []byte(in.Content), perm)
	if err != nil {
		return agentFileChange{}, err
	}
	if created && uid >= 0 {
		_ = root.Lchown(rel, uid, gid)
	}
	diff, added, removed := agentUnifiedDiff(rel, old, in.Content)
	return agentFileChange{Path: agentDisplayPath(rel), Created: created, Bytes: nfi.Size(), Added: added, Removed: removed, Diff: diff,
		rel: rel, fstamp: newAgentFileStamp(rel, nfi)}, nil
}

// agentEnsureDirs 逐段创建目录（0700，属主对齐工作区）；已有段是符号链接或文件时拒绝。
func agentEnsureDirs(root *os.Root, rel string, uid, gid int) error {
	segs := strings.Split(rel, "/")
	for i := range segs {
		cur := strings.Join(segs[:i+1], "/")
		fi, err := root.Lstat(cur)
		switch {
		case err == nil:
			if fi.Mode()&os.ModeSymlink != 0 {
				return agentFileErrf("symlink", "不支持符号链接：%s", agentDisplayPath(cur))
			}
			if !fi.IsDir() {
				return agentFileErrf("not_dir", "%s 不是目录", agentDisplayPath(cur))
			}
		case errors.Is(err, fs.ErrNotExist):
			if err := root.Mkdir(cur, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("创建目录: %w", err)
			}
			if uid >= 0 {
				if err := root.Lchown(cur, uid, gid); err != nil {
					return fmt.Errorf("设置目录属主: %w", err)
				}
			}
		default:
			return fmt.Errorf("检查目录: %w", err)
		}
	}
	return nil
}

// agentAtomicWrite 先写同目录临时文件再改名；保留权限与属主。
func agentAtomicWrite(ctx context.Context, root *os.Root, rel string, data []byte, perm fs.FileMode) (fs.FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmp := path.Join(path.Dir(rel), ".zeokeel-edit-"+hex.EncodeToString(rnd[:]))
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return nil, fmt.Errorf("写入文件: %w", err)
	}
	_, werr := f.Write(data)
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = root.Remove(tmp)
		if errors.Is(werr, syscall.ENOSPC) {
			return nil, agentFileErrf("no_space", "工作区空间不足，无法写入")
		}
		return nil, fmt.Errorf("写入文件: %w", werr)
	}
	if uid, gid := workspaceOwner(root); uid >= 0 {
		_ = root.Lchown(tmp, uid, gid)
	}
	if err := root.Rename(tmp, rel); err != nil {
		_ = root.Remove(tmp)
		return nil, fmt.Errorf("写入文件: %w", err)
	}
	return root.Lstat(rel)
}

// ---- 差异 ----

// agentUnifiedDiff 生成统一差异（最多 agentDiffMaxLines 行）与新增 / 删除行数。
func agentUnifiedDiff(rel, a, b string) (string, int, int) {
	al, bl := agentSplitLines(a), agentSplitLines(b)
	// 去掉共同前后缀
	pre := 0
	for pre < len(al) && pre < len(bl) && al[pre] == bl[pre] {
		pre++
	}
	suf := 0
	for suf < len(al)-pre && suf < len(bl)-pre && al[len(al)-1-suf] == bl[len(bl)-1-suf] {
		suf++
	}
	am, bm := al[pre:len(al)-suf], bl[pre:len(bl)-suf]
	type op struct {
		kind byte // ' ' '-' '+'
		text string
		ai   int // 原文件行号（0 起）
	}
	var ops []op
	if len(am)*len(bm) <= agentDiffLCSMaxCells {
		// LCS 动态规划
		n, m := len(am), len(bm)
		dp := make([][]int32, n+1)
		for i := range dp {
			dp[i] = make([]int32, m+1)
		}
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				if am[i] == bm[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else {
					dp[i][j] = max(dp[i+1][j], dp[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < n || j < m {
			switch {
			case i < n && j < m && am[i] == bm[j]:
				ops = append(ops, op{' ', am[i], pre + i})
				i++
				j++
			case i < n && (j == m || dp[i+1][j] >= dp[i][j+1]):
				ops = append(ops, op{'-', am[i], pre + i})
				i++
			default:
				ops = append(ops, op{'+', bm[j], pre + i})
				j++
			}
		}
	} else {
		for i, s := range am {
			ops = append(ops, op{'-', s, pre + i})
		}
		for _, s := range bm {
			ops = append(ops, op{'+', s, pre + len(am)})
		}
	}
	added, removed := 0, 0
	for _, o := range ops {
		switch o.kind {
		case '+':
			added++
		case '-':
			removed++
		}
	}
	if added == 0 && removed == 0 {
		return "", 0, 0
	}
	// 拼上下文
	var lines []string
	lines = append(lines, "--- a/"+rel, "+++ b/"+rel)
	start := max(0, pre-agentDiffContext)
	lines = append(lines, fmt.Sprintf("@@ 第 %d 行起 @@", start+1))
	for k := start; k < pre; k++ {
		lines = append(lines, " "+al[k])
	}
	for _, o := range ops {
		lines = append(lines, string(o.kind)+o.text)
	}
	for k := len(al) - suf; k < len(al) && k < len(al)-suf+agentDiffContext; k++ {
		lines = append(lines, " "+al[k])
	}
	if len(lines) > agentDiffMaxLines {
		more := len(lines) - agentDiffMaxLines
		lines = append(lines[:agentDiffMaxLines], fmt.Sprintf("…（还有 %d 行差异未显示）", more))
	}
	for i, l := range lines {
		if utf8.RuneCountInString(l) > 500 {
			lines[i] = string([]rune(l)[:500]) + "…"
		}
	}
	return strings.Join(lines, "\n"), added, removed
}

func agentSplitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}
