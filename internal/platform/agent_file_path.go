package platform

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
)

// 助理文件工具的路径解析与安全打开（第 21.8.7 节，ADR-311）。
//
// 模型给出的路径可以是相对工作区的路径（uploads/a.yaml）或沙箱内的绝对路径（/mnt/workspace/uploads/a.yaml）；
// 其他绝对路径、越出工作区的 `..`、NUL / 反斜杠一律拒绝。访问经 os.Root 打开工作区根，并逐段 Lstat 拒绝符号链接，
// 与第 21.11 节文件页面同一口径。隐藏段（以 . 开头）显式给出时允许访问（列出 / 搜索默认跳过）。

const agentSandboxWorkspace = "/mnt/workspace"

// agentFileError 是文件工具回灌模型的业务错误（code + 中文说明）。
type agentFileError struct {
	Code string
	Msg  string
}

func (e *agentFileError) Error() string { return e.Msg }

func agentFileErrf(code, format string, args ...any) error {
	return &agentFileError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// agentWorkspaceRel 把模型给出的路径规整为相对工作区的路径；工作区根返回 "."。
func agentWorkspaceRel(p string) (string, error) {
	p = strings.TrimSpace(p)
	if strings.ContainsRune(p, 0) || strings.Contains(p, `\`) {
		return "", agentFileErrf("invalid_path", "路径包含非法字符")
	}
	switch {
	case p == agentSandboxWorkspace || p == agentSandboxWorkspace+"/":
		return ".", nil
	case strings.HasPrefix(p, agentSandboxWorkspace+"/"):
		p = strings.TrimPrefix(p, agentSandboxWorkspace+"/")
	case strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~"):
		return "", agentFileErrf("invalid_path", "只能访问工作区 %s 内的文件（可写相对路径，如 uploads/文件名）", agentSandboxWorkspace)
	}
	if p == "" {
		return ".", nil
	}
	c := path.Clean(p)
	if c == ".." || strings.HasPrefix(c, "../") {
		return "", agentFileErrf("invalid_path", "只能访问工作区 %s 内的文件（路径不能越出工作区）", agentSandboxWorkspace)
	}
	return c, nil
}

// agentDisplayPath 是给模型看的沙箱内绝对路径。
func agentDisplayPath(rel string) string {
	if rel == "." || rel == "" {
		return agentSandboxWorkspace
	}
	return agentSandboxWorkspace + "/" + rel
}

// agentOpenWorkspace 打开工作区根；不存在时给出业务化错误。
func agentOpenWorkspace(dir string) (*os.Root, error) {
	r, err := openWorkspaceRoot(dir)
	if errors.Is(err, errWorkspaceMissing) {
		return nil, agentFileErrf("not_found", "工作区还是空的（没有任何文件）")
	}
	if err != nil {
		return nil, err
	}
	return r, nil
}

// agentLstatChain 逐段检查：中间段必须是真实目录，任何一段是符号链接都拒绝。返回末段信息（不存在时 fs.ErrNotExist）。
func agentLstatChain(root *os.Root, rel string) (fs.FileInfo, error) {
	if rel == "." {
		return root.Lstat(".")
	}
	segs := strings.Split(rel, "/")
	for i := 1; i <= len(segs); i++ {
		cur := strings.Join(segs[:i], "/")
		fi, err := root.Lstat(cur)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
				return nil, fs.ErrNotExist
			}
			return nil, fmt.Errorf("读取文件信息: %w", err)
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, agentFileErrf("symlink", "不支持符号链接：%s", agentDisplayPath(cur))
		}
		if i < len(segs) && !fi.IsDir() {
			return nil, fs.ErrNotExist
		}
		if i == len(segs) {
			return fi, nil
		}
	}
	return nil, fs.ErrNotExist
}

// agentStatRegular 返回普通文件信息；目录、不存在、特殊文件给出业务化错误。
func agentStatRegular(root *os.Root, rel string) (fs.FileInfo, error) {
	if rel == "." {
		return nil, agentFileErrf("is_dir", "这是目录，请用 list_files 查看其中的文件")
	}
	fi, err := agentLstatChain(root, rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, agentFileErrf("not_found", "文件不存在：%s（可用 list_files 查看工作区文件）", agentDisplayPath(rel))
	}
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, agentFileErrf("is_dir", "%s 是目录，请用 list_files 查看其中的文件", agentDisplayPath(rel))
	}
	if !fi.Mode().IsRegular() {
		return nil, agentFileErrf("not_regular", "%s 不是普通文件", agentDisplayPath(rel))
	}
	return fi, nil
}

// agentOpenRegular 以 O_NOFOLLOW 打开普通文件并复核类型。
func agentOpenRegular(root *os.Root, rel string) (*os.File, fs.FileInfo, error) {
	if _, err := agentStatRegular(root, rel); err != nil {
		return nil, nil, err
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, agentFileErrf("not_found", "无法打开文件：%s", agentDisplayPath(rel))
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, agentFileErrf("not_regular", "%s 不是普通文件", agentDisplayPath(rel))
	}
	return f, fi, nil
}

// agentFileStamp 标识一次读取 / 写入时文件的版本（修改时间 + 大小）；edit_file / write_file 据此判断读后是否被改动。
type agentFileStamp struct {
	Path    string `json:"path"`
	ModNano int64  `json:"modNano"`
	Size    int64  `json:"size"`
}

func newAgentFileStamp(rel string, fi fs.FileInfo) *agentFileStamp {
	return &agentFileStamp{Path: rel, ModNano: fi.ModTime().UnixNano(), Size: fi.Size()}
}

func (s *agentFileStamp) matches(fi fs.FileInfo) bool {
	return s != nil && s.ModNano == fi.ModTime().UnixNano() && s.Size == fi.Size()
}

// agentFileTypeName 是业务化的文件类型名（list_files 与上传概况）。
func agentFileTypeName(name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".txt", ".log":
		return "文本"
	case ".md", ".markdown":
		return "Markdown 文档"
	case ".csv", ".tsv":
		return "CSV 表格"
	case ".xlsx", ".xlsm", ".xls":
		return "Excel 表格"
	case ".docx", ".doc":
		return "Word 文档"
	case ".pptx", ".ppt":
		return "PPT 演示文稿"
	case ".pdf":
		return "PDF"
	case ".json":
		return "JSON"
	case ".yaml", ".yml":
		return "YAML"
	case ".xml":
		return "XML"
	case ".html", ".htm":
		return "网页"
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".svg":
		return "图片"
	case ".zip", ".tar", ".gz", ".tgz", ".7z", ".rar", ".bz2", ".xz":
		return "压缩包"
	case ".py", ".js", ".ts", ".go", ".java", ".sh", ".sql", ".c", ".cpp", ".rs", ".rb", ".php":
		return "代码"
	case "":
		return "文件"
	}
	return strings.ToUpper(strings.TrimPrefix(ext, ".")) + " 文件"
}

// agentFormatSize 把字节数格式化为 "53.2 KB"。
func agentFormatSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d 字节", n)
}
