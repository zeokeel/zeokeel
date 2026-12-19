package platform

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/sandbox"
)

// 个人助理工作区文件 platform.assistant.file.list / get / upload / delete（workbench 契约；仅界面、仅本人）。
//
// 工作区根 = 运行时设置 UsersDir/<userId>/workspace（与 sandbox.Layout.SessionPaths 同一计算）。
// 「工作区可用」= 已注入运行时引擎且 Settings().Normalize().Enabled 为真；目录不存在时 list 返回空、upload 时创建。
// 路径一律是相对工作区的 `/` 分隔路径：拒绝绝对路径、`..`、`.`、空段、NUL 与反斜杠；任何段以 `.` 开头视为隐藏文件，
// 不列出、不可读（按不存在处理）。文件访问经 os.OpenRoot 打开工作区根，且逐段 Lstat 拒绝符号链接，防止逃逸。

const (
	workspaceUploadMaxBytes   = 2 << 20  // 上传解码后上限（/api/call 请求体上限 4 MiB）
	workspaceDownloadMaxBytes = 20 << 20 // 在线读取上限
	workspaceListMaxDepth     = 8        // 列出的最大路径段数
	workspaceListScanCap      = 20000    // 单次列出最多扫描的文件数（防止超大目录拖慢请求）
	workspaceUploadNameMax    = 200
	workspaceDefaultUploadDir = "uploads"
	workspaceListDefaultLimit = 200
	workspaceListMaxLimit     = 500
	workspaceTaskGrace        = 10 * time.Second // 终态任务时间窗的宽限（产物落盘晚于状态迁移）
	workspaceArtifactTaskCap  = 200              // 工作区不可用时最多读取的带产物任务数

	// workspaceLayoutImage 仅用于借 sandbox.Layout 计算 workspace 路径（与基础镜像无关）。
	workspaceLayoutImage   = "0000000000000000000000000000000000000000000000000000000000000000"
	workspaceLayoutRuntime = "workspace"

	assistantFileExampleGet    = "reports/示例报告.md"
	assistantFileExampleDelete = "uploads/待删除.txt"
)

//go:embed agent_files.sql
var assistantFilesSQLText string

var assistantFilesSQL = parseNamedSQL(assistantFilesSQLText)

func assistantFilesQ(name string) string { return namedQ(assistantFilesSQL, "agent_files.sql", name) }

// workspaceFile 是工作区中的一个普通文件。
type workspaceFile struct {
	Path        string
	Name        string
	Bytes       int64
	Mime        string
	ModifiedAt  time.Time
	Previewable bool
}

func errFileNotFound() *contract.Error {
	return contract.Errorf(contract.CodeNotFound, "文件不存在")
}

// errWorkspaceMissing 表示工作区根目录尚不存在。
var errWorkspaceMissing = errors.New("工作区目录不存在")

// cleanWorkspacePath 校验相对工作区的路径（字段 path）。
func cleanWorkspacePath(p string) (string, error) { return cleanWorkspaceRel("path", p, false) }

// cleanWorkspaceRel 校验相对路径；hiddenInvalid=false 时隐藏段按不存在（not_found）处理，true 时按 validation_failed。
func cleanWorkspaceRel(field, p string, hiddenInvalid bool) (string, error) {
	if p == "" {
		return "", validation(field, reasonRequired, "路径不能为空")
	}
	if strings.ContainsRune(p, 0) || strings.Contains(p, `\`) {
		return "", validation(field, reasonInvalid, "路径包含非法字符")
	}
	if strings.HasPrefix(p, "/") {
		return "", validation(field, reasonInvalid, "只能使用工作区内的相对路径")
	}
	hidden := false
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", validation(field, reasonInvalid, "路径不合法")
		}
		if strings.HasPrefix(seg, ".") {
			hidden = true
		}
	}
	if hidden {
		if hiddenInvalid {
			return "", validation(field, reasonInvalid, "不能使用隐藏目录")
		}
		return "", errFileNotFound()
	}
	return p, nil
}

// workspaceMime 按扩展名推断 MIME（去掉参数）；未知为 application/octet-stream。
func workspaceMime(name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case "":
		return "application/octet-stream"
	case ".md", ".markdown":
		return "text/markdown"
	case ".csv":
		return "text/csv"
	case ".txt", ".log":
		return "text/plain"
	case ".json":
		return "application/json"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	case ".svg":
		return "image/svg+xml"
	}
	if t := mime.TypeByExtension(ext); t != "" {
		if mt, _, err := mime.ParseMediaType(t); err == nil {
			return mt
		}
	}
	return "application/octet-stream"
}

// workspacePreviewable 报告界面能否在线预览该 MIME。
func workspacePreviewable(m string) bool {
	switch m {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "application/pdf", "application/json":
		return true
	}
	return strings.HasPrefix(m, "text/")
}

func newWorkspaceFile(rel string, fi fs.FileInfo) workspaceFile {
	name := path.Base(rel)
	m := workspaceMime(name)
	return workspaceFile{Path: rel, Name: name, Bytes: fi.Size(), Mime: m, ModifiedAt: fi.ModTime().UTC(), Previewable: workspacePreviewable(m)}
}

// openWorkspaceRoot 打开工作区根；不存在返回 errWorkspaceMissing；根本身是符号链接或不是目录时拒绝。
func openWorkspaceRoot(dir string) (*os.Root, error) {
	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errWorkspaceMissing
	}
	if err != nil {
		return nil, fmt.Errorf("检查工作区目录: %w", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, contract.Errorf(contract.CodeUnavailable, "工作区目录异常，请联系管理员处理")
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("打开工作区目录: %w", err)
	}
	return r, nil
}

// statWorkspaceRegular 逐段 Lstat：中间段必须是真实目录（不是符号链接），末段必须是普通文件；否则 not_found。
func statWorkspaceRegular(root *os.Root, rel string) (fs.FileInfo, error) {
	segs := strings.Split(rel, "/")
	for i := 1; i < len(segs); i++ {
		fi, err := root.Lstat(strings.Join(segs[:i], "/"))
		if err != nil {
			return nil, workspaceStatErr(err)
		}
		if !fi.IsDir() {
			return nil, errFileNotFound()
		}
	}
	fi, err := root.Lstat(rel)
	if err != nil {
		return nil, workspaceStatErr(err)
	}
	if !fi.Mode().IsRegular() {
		return nil, errFileNotFound()
	}
	return fi, nil
}

func workspaceStatErr(err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return errFileNotFound()
	}
	return fmt.Errorf("读取工作区文件信息: %w", err)
}

// listWorkspaceFiles 递归列出工作区普通文件（不含目录、隐藏项、符号链接；路径段数 ≤ 8），按 modifiedAt 降序取前 limit 项。
// keep 非空时只保留其返回 true 的文件。目录不存在返回空列表。
func listWorkspaceFiles(ctx context.Context, dir string, limit int, keep func(workspaceFile) bool) ([]workspaceFile, bool, error) {
	root, err := openWorkspaceRoot(dir)
	if errors.Is(err, errWorkspaceMissing) {
		return []workspaceFile{}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer root.Close()
	all := []workspaceFile{}
	scanned := 0
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			if p == "." {
				return werr
			}
			return nil // 个别目录不可读：跳过
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		depth := strings.Count(p, "/") + 1
		if d.IsDir() {
			if depth >= workspaceListMaxDepth {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // 符号链接、设备、管道等一律不列出
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		scanned++
		if scanned > workspaceListScanCap {
			return fs.SkipAll
		}
		f := newWorkspaceFile(p, fi)
		if keep != nil && !keep(f) {
			return nil
		}
		all = append(all, f)
		return nil
	})
	if err != nil {
		return nil, false, fmt.Errorf("列出工作区文件: %w", err)
	}
	sortWorkspaceFiles(all)
	truncated := scanned > workspaceListScanCap
	if limit > 0 && len(all) > limit {
		all, truncated = all[:limit], true
	}
	return all, truncated, nil
}

func sortWorkspaceFiles(fs []workspaceFile) {
	sort.SliceStable(fs, func(i, j int) bool {
		if !fs[i].ModifiedAt.Equal(fs[j].ModifiedAt) {
			return fs[i].ModifiedAt.After(fs[j].ModifiedAt)
		}
		return fs[i].Path < fs[j].Path
	})
}

// readWorkspaceFile 读取工作区普通文件；超过 max 返回 validation_failed（field path）。
func readWorkspaceFile(ctx context.Context, dir, rel string, max int64) (workspaceFile, []byte, error) {
	if err := ctx.Err(); err != nil {
		return workspaceFile{}, nil, err
	}
	rel, err := cleanWorkspacePath(rel)
	if err != nil {
		return workspaceFile{}, nil, err
	}
	root, err := openWorkspaceRoot(dir)
	if errors.Is(err, errWorkspaceMissing) {
		return workspaceFile{}, nil, errFileNotFound()
	}
	if err != nil {
		return workspaceFile{}, nil, err
	}
	defer root.Close()
	fi, err := statWorkspaceRegular(root, rel)
	if err != nil {
		return workspaceFile{}, nil, err
	}
	tooBig := func() error {
		return validation("path", reasonInvalid, "文件超过 20 MB，暂不支持在线下载")
	}
	if fi.Size() > max {
		return workspaceFile{}, nil, tooBig()
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return workspaceFile{}, nil, workspaceStatErr(err)
	}
	defer f.Close()
	if ofi, err := f.Stat(); err != nil || !ofi.Mode().IsRegular() {
		return workspaceFile{}, nil, errFileNotFound()
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return workspaceFile{}, nil, fmt.Errorf("读取工作区文件: %w", err)
	}
	if int64(len(data)) > max {
		return workspaceFile{}, nil, tooBig()
	}
	wf := newWorkspaceFile(rel, fi)
	wf.Bytes = int64(len(data))
	return wf, data, nil
}

// validateUploadName 校验上传文件名（只允许单个文件名）。
func validateUploadName(name string) error {
	if strings.TrimSpace(name) == "" {
		return validation("name", reasonRequired, "文件名不能为空")
	}
	if utf8.RuneCountInString(name) > workspaceUploadNameMax {
		return validation("name", reasonInvalid, fmt.Sprintf("文件名不得超过 %d 个字符", workspaceUploadNameMax))
	}
	if strings.ContainsAny(name, `/\`) {
		return validation("name", reasonInvalid, "文件名不能包含路径分隔符")
	}
	if strings.HasPrefix(name, ".") {
		return validation("name", reasonInvalid, "文件名不能以 . 开头")
	}
	for _, r := range name {
		if r == 0 || unicode.IsControl(r) {
			return validation("name", reasonInvalid, "文件名包含非法字符")
		}
	}
	return nil
}

// uploadNameVariant 生成同名不覆盖的候选名：报价单.xlsx → 报价单 (n).xlsx。
func uploadNameVariant(name string, n int) string {
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	return fmt.Sprintf("%s (%d)%s", stem, n, ext)
}

// ensureWorkspaceDir 在工作区根不存在时创建（users 与用户目录 0711、workspace 0700；与 sandbox.Manager.Prepare 一致）。
func ensureWorkspaceDir(dir string) error {
	if _, err := os.Lstat(dir); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return nil // 已存在（是否为真实目录由 openWorkspaceRoot 检查）或其他错误交给后续处理
	}
	userDir := filepath.Dir(dir)
	usersDir := filepath.Dir(userDir)
	if err := os.MkdirAll(usersDir, 0o711); err != nil {
		return fmt.Errorf("创建运行时用户目录: %w", err)
	}
	for _, d := range []struct {
		p    string
		mode os.FileMode
	}{{userDir, 0o711}, {dir, 0o700}} {
		if err := os.Mkdir(d.p, d.mode); err != nil {
			if errors.Is(err, fs.ErrExist) {
				continue
			}
			return fmt.Errorf("创建工作区目录: %w", err)
		}
		if err := os.Chmod(d.p, d.mode); err != nil {
			return fmt.Errorf("设置工作区目录权限: %w", err)
		}
	}
	return nil
}

// deleteWorkspaceFile 删除工作区普通文件（目录、符号链接、隐藏文件按不存在处理）。
func deleteWorkspaceFile(ctx context.Context, dir, rel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rel, err := cleanWorkspacePath(rel)
	if err != nil {
		return err
	}
	root, err := openWorkspaceRoot(dir)
	if errors.Is(err, errWorkspaceMissing) {
		return errFileNotFound()
	}
	if err != nil {
		return err
	}
	defer root.Close()
	if _, err := statWorkspaceRegular(root, rel); err != nil {
		return err
	}
	if err := root.Remove(rel); err != nil {
		return workspaceStatErr(err)
	}
	return nil
}

// ---- 能力 ----

type assistantWorkspaceState struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

type assistantAppFile struct {
	App    string `json:"app"`
	FileID string `json:"fileId"`
}

type assistantFileItem struct {
	Path        string            `json:"path"`
	Name        string            `json:"name"`
	Bytes       int64             `json:"bytes"`
	Mime        string            `json:"mime"`
	ModifiedAt  time.Time         `json:"modifiedAt"`
	Previewable bool              `json:"previewable"`
	Source      string            `json:"source"`
	TaskID      *uuid.UUID        `json:"taskId,omitempty"`
	AppFile     *assistantAppFile `json:"appFile,omitempty"`
	Change      string            `json:"change,omitempty"` // 带 taskId 列出时：created | modified（ADR-348）
	Role        string            `json:"role,omitempty"`   // 来源角色（ADR-362）：deliverable | edited | process
}

type assistantFileListOut struct {
	Workspace assistantWorkspaceState `json:"workspace"`
	Items     []assistantFileItem     `json:"items"`
	Truncated bool                    `json:"truncated"`
	// HiddenCount 是默认视图隐藏的助理过程文件数（all=true 时为 0）；LegacyHiddenCount 是其中升级整理时收起的历史文件数（ADR-362）。
	HiddenCount       int `json:"hiddenCount"`
	LegacyHiddenCount int `json:"legacyHiddenCount,omitempty"`
}

type assistantFileGetOut struct {
	Path          string    `json:"path"`
	Name          string    `json:"name"`
	Bytes         int64     `json:"bytes"`
	Mime          string    `json:"mime"`
	ModifiedAt    time.Time `json:"modifiedAt"`
	ContentBase64 string    `json:"contentBase64"`
}

func workspaceItem(f workspaceFile, taskID *uuid.UUID) assistantFileItem {
	return assistantFileItem{Path: f.Path, Name: f.Name, Bytes: f.Bytes, Mime: f.Mime, ModifiedAt: f.ModifiedAt,
		Previewable: f.Previewable, Source: "workspace", TaskID: taskID}
}

// assistantWorkspaceDir 返回用户工作区根；ok=false 表示工作区不可用（未注入引擎或运行时未启用）。
func (s *Service) assistantWorkspaceDir(userID uuid.UUID) (string, bool, error) {
	e := s.runtimeEngine()
	if e == nil {
		return "", false, nil
	}
	st := e.Settings().Normalize()
	if !st.Enabled {
		return "", false, nil
	}
	p, err := sandbox.Layout{RootfsDir: st.RootfsDir, UsersDir: st.UsersDir}.SessionPaths(sandbox.Session{
		UserID: userID.String(), RuntimeID: workspaceLayoutRuntime, BaseImage: workspaceLayoutImage})
	if err != nil {
		return "", false, contract.Wrap(contract.CodeInternal, err, "计算工作区目录失败")
	}
	return p.WorkspaceDir, true, nil
}

func (s *Service) assistantFileSpecs() []contract.CapabilitySpec {
	pathIn := prop("path", `{"type":"string","minLength":1,"maxLength":1024,"description":"相对工作区的路径（/ 分隔）"}`)
	itemProps := `"path":{"type":"string"},"name":{"type":"string"},"bytes":{"type":"integer"},"mime":{"type":"string"},` +
		`"modifiedAt":` + dateTime + `,"previewable":{"type":"boolean"},"source":{"type":"string","enum":["workspace","artifact"]},` +
		`"taskId":` + uuidType + `,"appFile":{"type":"object","properties":{"app":{"type":"string"},"fileId":{"type":"string"}},"required":["app","fileId"]}` +
		`,"change":{"type":"string","enum":["created","modified"]},"role":{"type":"string","enum":["deliverable","edited","process"]}`
	itemOut := outSchema(itemProps, "path", "name", "bytes", "mime", "modifiedAt", "previewable", "source")
	exItem := `{"path":"uploads/报价单.xlsx","name":"报价单.xlsx","bytes":4,"mime":"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet","modifiedAt":"2026-12-14T09:00:00Z","previewable":false,"source":"workspace"}`

	list := querySpec("platform.assistant.file.list", "助理工作区文件",
		"列出个人助理工作区（助理电脑）中的文件，按修改时间倒序。给出 taskId 时只列出该任务的产物与任务运行期间修改过的文件。"+
			"默认不列出助理的过程文件（role=process：任务中间产生、员工之后没改过的文件），hiddenCount 为隐藏的个数，all=true 时全部列出。"+
			"助理电脑未启用时 workspace.available=false，只列出任务产物记录。只能查看本人的文件。",
		prop("taskId", uuidType)+","+prop("limit", `{"type":"integer","minimum":1,"maximum":500,"default":200}`)+","+
			prop("all", `{"type":"boolean","default":false,"description":"是否包含助理过程文件"}`),
		outSchema(`"workspace":{"type":"object","properties":{"available":{"type":"boolean"},"reason":{"type":"string","enum":["runtime_disabled"]}},"required":["available"]},`+
			`"items":{"type":"array","items":`+itemOut+`},"truncated":{"type":"boolean"},"hiddenCount":{"type":"integer","minimum":0},`+
			`"legacyHiddenCount":{"type":"integer","minimum":0}`, "workspace", "items", "truncated"),
		s.assistantFileList,
		ex("我的文件", `{}`, `{"workspace":{"available":true},"items":[`+exItem+`],"truncated":false,"hiddenCount":0}`))
	uiOnly(&list)

	get := querySpec("platform.assistant.file.get", "读取工作区文件",
		"读取个人助理工作区中的一个文件（Base64 内容，最大 20 MB）。助理电脑未启用时不可用。只能读取本人的文件。",
		pathIn,
		outSchema(`"path":{"type":"string"},"name":{"type":"string"},"bytes":{"type":"integer"},"mime":{"type":"string"},"modifiedAt":`+dateTime+
			`,"contentBase64":{"type":"string","contentEncoding":"base64"}`, "path", "name", "bytes", "mime", "modifiedAt", "contentBase64"),
		s.assistantFileGet,
		ex("读取报告", `{"path":"`+assistantFileExampleGet+`"}`, ""))
	get.Input = json.RawMessage(objSchema(pathIn, "path"))
	uiOnly(&get)

	upload := mutationSpec("platform.assistant.file.upload", "上传文件到助理工作区",
		"把一个文件（解码后最大 2 MB）上传到个人助理工作区，默认放在 uploads 目录；同名文件不会被覆盖，自动改名为「名称 (1).扩展名」。"+
			"大文件先用 platform.assistant.file.upload.begin 分片上传，传完后以 uploadId（代替 contentBase64）提交。助理电脑未启用时不可用。",
		contract.RiskLow, false,
		prop("name", `{"type":"string","minLength":1,"maxLength":200,"description":"文件名（不含目录）"}`)+","+
			prop("contentBase64", `{"type":"string","minLength":0,"maxLength":2800000,"contentEncoding":"base64","description":"文件内容（Base64）"}`)+","+
			prop("dir", `{"type":"string","minLength":1,"maxLength":512,"default":"uploads","description":"工作区内的目标目录"}`)+","+
			prop("uploadId", `{"type":"string","minLength":1,"maxLength":4096,"description":"分片上传的 uploadId（传完后提交，ADR-477）"}`),
		itemOut, []string{"name"}, s.assistantFileUpload,
		ex("上传报价单", `{"name":"报价单.xlsx","contentBase64":"UEsDBA=="}`, ""))
	uiOnly(&upload)
	upload.Scopes = []string{"platform:write"}

	del := mutationSpec("platform.assistant.file.delete", "删除工作区文件",
		"删除个人助理工作区中的一个文件（只删除普通文件，不删除目录）。助理电脑未启用时不可用。",
		contract.RiskMedium, true, pathIn, outSchema(`"path":{"type":"string"},"deleted":{"type":"boolean","enum":[true]}`, "path", "deleted"),
		[]string{"path"}, s.assistantFileDelete,
		ex("删除文件", `{"path":"`+assistantFileExampleDelete+`"}`, `{"path":"`+assistantFileExampleDelete+`","deleted":true}`))
	uiOnly(&del)
	del.Scopes = []string{"platform:write"}
	download := querySpec("platform.assistant.file.download", "下载工作区文件",
		"为本人工作区中的一个文件（path）、多个文件或文件夹（paths）、一个文件夹（dir）签发 10 分钟有效的下载地址；"+
			"单个文件流式下载、支持断点续传，多个文件或文件夹打包为 zip（有大小上限）。助理电脑未启用时不可用。",
		pathIn+","+prop("paths", `{"type":"array","minItems":1,"maxItems":200,"items":{"type":"string","minLength":1,"maxLength":1024}}`)+","+
			prop("dir", `{"type":"string","minLength":1,"maxLength":1024}`),
		outSchema(`"url":{"type":"string"},"name":{"type":"string"},"bytes":{"type":"integer"},"files":{"type":"integer"},"zip":{"type":"boolean"},"expiresAt":`+dateTime,
			"url", "name", "bytes", "files", "zip", "expiresAt"),
		s.assistantFileDownload,
		ex("下载报告", `{"path":"`+assistantFileExampleGet+`"}`, ""),
		ex("打包下载文件夹", `{"dir":"reports"}`, ""))
	uiOnly(&download)

	attach := mutationSpec(assistantFileAttachID, "保存工作区文件到记录附件",
		"把本人工作区（/mnt/workspace）中的一个文件保存为某条业务记录的附件：path 为相对工作区的路径；app、object 为应用与对象名，"+
			"recordId 为记录 ID（先用查询找到记录），field 为附件字段名（只能是你可写的附件字段）。多文件字段追加，单文件字段替换原附件。",
		contract.RiskLow, false,
		prop("path", `{"type":"string","title":"文件","minLength":1,"maxLength":1024,"description":"相对工作区的路径（/ 分隔）"}`)+","+
			prop("app", `{"type":"string","title":"应用","minLength":1,"maxLength":64}`)+","+
			prop("object", `{"type":"string","title":"对象","minLength":1,"maxLength":64}`)+","+
			prop("recordId", `{"type":"string","title":"记录","minLength":1,"maxLength":64}`)+","+
			prop("field", `{"type":"string","title":"附件字段","minLength":1,"maxLength":64}`),
		outSchema(`"app":{"type":"string"},"object":{"type":"string"},"recordId":{"type":"string"},"field":{"type":"string"},"fileId":{"type":"string"},`+
			`"name":{"type":"string"},"bytes":{"type":"integer"},"recordTitle":{"type":"string"}`, "app", "object", "recordId", "field", "fileId", "name", "bytes"),
		[]string{"path", "app", "object", "recordId", "field"}, s.assistantFileAttach,
		ex("把合同存到记录", `{"path":"reports/合同.pdf","app":"crm","object":"contract","recordId":"0193a5c0-0000-7000-8000-0000000c0001","field":"files"}`, ""))
	attach.Expose = contract.Exposure{UI: true, MCP: true} // MCP 只为进入助理工具目录（同定时任务）；Authorize 拒绝外部通道
	attach.Authorize = assistantAttachAgentOrUI
	attach.Scopes = []string{"platform:write"}
	specs := append([]contract.CapabilitySpec{list, get, upload, del, download, attach}, s.assistantFileR6Specs()...)
	specs = append(specs, s.assistantFileChunkedSpecs()...) // 分片上传（agent_files_chunked.go，ADR-477）
	return append(specs, s.assistantFileOrganizeSpecs()...) // 新建文件夹 / 重命名 / 移动（agent_files_organize.go，ADR-477）
}

// assistantTaskArtifact 是 agent_task.artifacts 的一项（第 20 章：{kind, name, bytes, sha256, app_key?, file_id?, workspace_path?}）。
type assistantTaskArtifact struct {
	Kind               string          `json:"kind"`
	Name               string          `json:"name"`
	Bytes              int64           `json:"bytes"`
	AppKey             string          `json:"app_key"`
	AppKeyCamel        string          `json:"appKey"`
	FileID             json.RawMessage `json:"file_id"`
	FileIDCamel        json.RawMessage `json:"fileId"`
	WorkspacePath      string          `json:"workspace_path"`
	WorkspacePathCamel string          `json:"workspacePath"`
	Role               string          `json:"role"`
}

func rawIDString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return strings.TrimSpace(string(raw))
}

// assistantFileTask 是 file.list 用到的任务字段。
type assistantFileTask struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	State     TaskState
	CreatedAt time.Time
	UpdatedAt time.Time
	Artifacts []byte
}

// artifactItems 把任务产物映射为列表项：有 workspace_path 且工作区可读时映射到工作区文件（source=workspace），否则 source=artifact。
func artifactItems(root *os.Root, t assistantFileTask) []assistantFileItem {
	var arts []assistantTaskArtifact
	if len(t.Artifacts) == 0 || json.Unmarshal(t.Artifacts, &arts) != nil {
		return nil
	}
	taskID := t.ID
	var out []assistantFileItem
	for _, a := range arts {
		if a.Kind != "" && a.Kind != "file" {
			continue
		}
		wp := a.WorkspacePath
		if wp == "" {
			wp = a.WorkspacePathCamel
		}
		if wp != "" {
			if clean, err := cleanWorkspacePath(wp); err == nil {
				wp = clean
				if root != nil {
					if fi, err := statWorkspaceRegular(root, wp); err == nil {
						out = append(out, workspaceItem(newWorkspaceFile(wp, fi), &taskID))
						continue
					}
				}
			} else {
				wp = ""
			}
		}
		name := a.Name
		if name == "" && wp != "" {
			name = path.Base(wp)
		}
		if name == "" {
			continue
		}
		p := wp
		if p == "" {
			p = name
		}
		item := assistantFileItem{Path: p, Name: name, Bytes: a.Bytes, Mime: workspaceMime(name), ModifiedAt: t.UpdatedAt.UTC(),
			Source: "artifact", TaskID: &taskID}
		app := a.AppKey
		if app == "" {
			app = a.AppKeyCamel
		}
		fid := rawIDString(a.FileID)
		if fid == "" {
			fid = rawIDString(a.FileIDCamel)
		}
		if app != "" && fid != "" {
			item.AppFile = &assistantAppFile{App: app, FileID: fid}
		}
		out = append(out, item)
	}
	return out
}

func sortFileItems(items []assistantFileItem) {
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].ModifiedAt.Equal(items[j].ModifiedAt) {
			return items[i].ModifiedAt.After(items[j].ModifiedAt)
		}
		return items[i].Path < items[j].Path
	})
}

func (s *Service) assistantFileList(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	me := c.Principal.UserID
	var in struct {
		TaskID *uuid.UUID `json:"taskId"`
		Limit  int        `json:"limit"`
		All    bool       `json:"all"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	limit := in.Limit
	if limit <= 0 {
		limit = workspaceListDefaultLimit
	}
	limit = min(limit, workspaceListMaxLimit)
	dir, avail, err := s.assistantWorkspaceFor(ctx, me, false)
	if err != nil {
		return nil, err
	}
	out := assistantFileListOut{Workspace: assistantWorkspaceState{Available: avail}, Items: []assistantFileItem{}}
	if !avail {
		out.Workspace.Reason = "runtime_disabled"
	}
	// 待删除（提交后删除失败、等待重试，ADR-302）的文件不再列出。
	var pending map[string]bool
	if avail {
		if pending, err = s.pendingFileCleanups(ctx, c, me); err != nil {
			return nil, err
		}
	}
	notPending := func(f workspaceFile) bool { return !pending[f.Path] }
	// 来源角色（ADR-362）：默认隐藏助理过程文件
	origins := fileOriginIndex{}
	if err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		origins, err = loadFileOrigins(ctx, tx, me)
		return err
	}); err != nil {
		return nil, err
	}
	hide := func(role string, legacy bool) bool {
		if in.All || role != FileRoleProcess {
			return false
		}
		out.HiddenCount++
		if legacy {
			out.LegacyHiddenCount++
		}
		return true
	}

	if in.TaskID == nil {
		if avail {
			roles := map[string]string{}
			files, truncated, err := listWorkspaceFiles(ctx, dir, limit, func(f workspaceFile) bool {
				if !notPending(f) {
					return false
				}
				role, legacy, _ := origins.roleOf(f.Path, f.ModifiedAt, f.Bytes)
				roles[f.Path] = role
				return !hide(role, legacy)
			})
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				it := workspaceItem(f, nil)
				it.Role = roles[f.Path]
				out.Items = append(out.Items, it)
			}
			out.Truncated = truncated
			return result(out), nil
		}
		var tasks []assistantFileTask
		if err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, assistantFilesQ("assistant_file_task_artifacts"), me, workspaceArtifactTaskCap)
			if err != nil {
				return err
			}
			tasks, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (assistantFileTask, error) {
				var t assistantFileTask
				var st string
				err := r.Scan(&t.ID, &st, &t.CreatedAt, &t.UpdatedAt, &t.Artifacts)
				t.State, t.UserID = TaskState(st), me
				return t, err
			})
			return err
		}); err != nil {
			return nil, fmt.Errorf("读取任务产物: %w", err)
		}
		for _, t := range tasks {
			roles := artifactRoles(t.Artifacts)
			for _, it := range artifactItems(nil, t) {
				it.Role = roles[it.Path]
				if hide(it.Role, false) {
					continue
				}
				out.Items = append(out.Items, it)
			}
		}
		sortFileItems(out.Items)
		if len(out.Items) > limit {
			out.Items, out.Truncated = out.Items[:limit], true
		}
		return result(out), nil
	}

	var t assistantFileTask
	t.ID = *in.TaskID
	if err := s.read(ctx, c, func(ctx context.Context, tx pgx.Tx) error {
		var st string
		err := tx.QueryRow(ctx, assistantFilesQ("assistant_file_task"), t.ID).Scan(&t.UserID, &st, &t.CreatedAt, &t.UpdatedAt, &t.Artifacts)
		t.State = TaskState(st)
		return err
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("任务")
		}
		return nil, fmt.Errorf("读取任务: %w", err)
	}
	if t.UserID != me {
		return nil, notFound("任务") // 不泄露他人任务是否存在
	}
	var root *os.Root
	if avail {
		r, err := openWorkspaceRoot(dir)
		switch {
		case err == nil:
			root = r
			defer r.Close()
		case !errors.Is(err, errWorkspaceMissing):
			return nil, err
		}
	}
	seen := map[string]bool{}
	for _, it := range artifactItems(root, t) {
		if seen[it.Path] {
			continue
		}
		seen[it.Path] = true
		out.Items = append(out.Items, it)
	}
	if avail {
		start := t.CreatedAt
		end := s.d.Now()
		if t.State.IsTerminal() {
			end = t.UpdatedAt.Add(workspaceTaskGrace)
		}
		files, truncated, err := listWorkspaceFiles(ctx, dir, limit+len(out.Items), func(f workspaceFile) bool {
			return !f.ModifiedAt.Before(start) && !f.ModifiedAt.After(end) && notPending(f)
		})
		if err != nil {
			return nil, err
		}
		out.Truncated = truncated
		taskID := t.ID
		for _, f := range files {
			if seen[f.Path] {
				continue
			}
			seen[f.Path] = true
			out.Items = append(out.Items, workspaceItem(f, &taskID))
		}
	}
	if avail {
		for i := range out.Items {
			fileChangeLabel(dir, &out.Items[i], t.CreatedAt)
		}
		if err := s.relabelReplacedFiles(ctx, c, me, dir, t.ID, out.Items, t.CreatedAt); err != nil {
			return nil, err
		}
	}
	artRoles := artifactRoles(t.Artifacts)
	kept := out.Items[:0]
	for _, it := range out.Items {
		role, legacy, known := "", false, false
		if it.Source == "workspace" {
			role, legacy, known = origins.roleOf(it.Path, it.ModifiedAt, it.Bytes)
		}
		if !known {
			role = artRoles[it.Path]
		}
		it.Role = role
		if hide(role, legacy) {
			continue
		}
		kept = append(kept, it)
	}
	out.Items = kept
	sortFileItems(out.Items)
	if len(out.Items) > limit {
		out.Items, out.Truncated = out.Items[:limit], true
	}
	return result(out), nil
}

func (s *Service) assistantFileGet(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	dir, avail, err := s.assistantWorkspaceFor(ctx, c.Principal.UserID, false)
	if err != nil {
		return nil, err
	}
	if !avail {
		return nil, contract.Errorf(contract.CodeUnavailable, "助理电脑未启用，暂时无法读取工作区文件")
	}
	f, data, err := readWorkspaceFile(ctx, dir, in.Path, workspaceDownloadMaxBytes)
	if err != nil {
		return nil, err
	}
	return result(assistantFileGetOut{Path: f.Path, Name: f.Name, Bytes: f.Bytes, Mime: f.Mime, ModifiedAt: f.ModifiedAt,
		ContentBase64: base64.StdEncoding.EncodeToString(data)}), nil
}

func (s *Service) assistantFileUpload(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Name          string  `json:"name"`
		ContentBase64 *string `json:"contentBase64"`
		Dir           string  `json:"dir"`
		UploadID      string  `json:"uploadId"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	dir, avail, err := s.assistantWorkspaceFor(ctx, c.Principal.UserID, true)
	if err != nil {
		return nil, err
	}
	if !avail {
		return nil, contract.Errorf(contract.CodeUnavailable, "助理电脑未启用，暂时无法上传文件")
	}
	if err := validateUploadName(in.Name); err != nil {
		return nil, err
	}
	if in.UploadID != "" { // 分片上传的提交（agent_files_chunked.go，ADR-477）
		if in.ContentBase64 != nil {
			return nil, validation("uploadId", reasonInvalid, "uploadId 与 contentBase64 只能给一个")
		}
		return s.commitChunkedUpload(ctx, c, dir, in.Name, in.UploadID)
	}
	if in.ContentBase64 == nil {
		return nil, validation("contentBase64", reasonRequired, "缺少文件内容")
	}
	return s.uploadInline(ctx, c, dir, in.Name, in.Dir, *in.ContentBase64)
}

// uploadInline 是 Base64 内容的一次性上传（≤ 2 MB）。
func (s *Service) uploadInline(ctx context.Context, c *contract.Call, dir, name, subdir, contentBase64 string) (*contract.Result, error) {
	in := struct{ Name, ContentBase64, Dir string }{name, contentBase64, subdir}
	if base64.StdEncoding.DecodedLen(len(in.ContentBase64)) > workspaceUploadMaxBytes+3 {
		return nil, validation("contentBase64", reasonInvalid, "文件超过 2 MB，请压缩或拆分后再上传")
	}
	data, err := base64.StdEncoding.DecodeString(in.ContentBase64)
	if err != nil {
		return nil, validation("contentBase64", reasonInvalid, "文件内容不是有效的 Base64")
	}
	if len(data) > workspaceUploadMaxBytes {
		return nil, validation("contentBase64", reasonInvalid, "文件超过 2 MB，请压缩或拆分后再上传")
	}
	// 先写临时文件（ADR-302）；事务可能重试，暂存只做一次。提交后再改名为最终文件，失败只删临时文件。
	var staged *stagedUpload
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if staged == nil {
			st, err := stageWorkspaceUpload(ctx, dir, in.Dir, in.Name, data)
			if err != nil {
				return nil, err
			}
			staged = &st
		}
		item := assistantFileItem{Path: staged.Rel, Name: path.Base(staged.Rel), Bytes: staged.Bytes, Mime: workspaceMime(staged.Rel),
			ModifiedAt: s.d.Now().UTC(), Previewable: workspacePreviewable(workspaceMime(staged.Rel)), Source: "workspace"}
		args, _ := json.Marshal(map[string]any{"path": staged.Rel, "bytes": staged.Bytes})
		return &outcome{Value: item, AuditArgs: args, Summary: map[string]any{"path": staged.Rel, "bytes": staged.Bytes}}, nil
	})
	if err != nil {
		if staged != nil {
			discardWorkspaceUpload(dir, *staged)
		}
		return nil, err
	}
	if staged == nil || res.Replayed { // 幂等重放：没有写入
		return res, nil
	}
	f, err := commitWorkspaceUpload(ctx, dir, *staged)
	if err != nil {
		discardWorkspaceUpload(dir, *staged)
		return nil, contract.Wrap(contract.CodeInternal, err, "保存上传文件失败，请重试")
	}
	return result(workspaceItem(f, nil)), nil
}

func (s *Service) assistantFileDelete(ctx context.Context, c *contract.Call) (*contract.Result, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := decodeArgs(c, &in); err != nil {
		return nil, err
	}
	me := c.Principal.UserID
	dir, avail, err := s.assistantWorkspaceFor(ctx, me, true)
	if err != nil {
		return nil, err
	}
	if !avail {
		return nil, contract.Errorf(contract.CodeUnavailable, "助理电脑未启用，暂时无法删除工作区文件")
	}
	rel, err := cleanWorkspacePath(in.Path)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"path": rel, "deleted": true}
	// 事务（审计 + 待删除行）提交后才删除文件（ADR-302）；删除失败保留待删除行，由维护任务重试。
	checked := false
	var delFI fs.FileInfo
	res, err := s.mutate(ctx, c, func(ctx context.Context, tx pgx.Tx) (*outcome, error) {
		if !checked {
			root, err := openWorkspaceRoot(dir)
			if errors.Is(err, errWorkspaceMissing) {
				return nil, errFileNotFound()
			}
			if err != nil {
				return nil, err
			}
			delFI, err = statWorkspaceRegular(root, rel)
			_ = root.Close()
			if err != nil {
				return nil, err
			}
			checked = true
		}
		if err := s.insertFileCleanup(ctx, tx, me, rel, delFI); err != nil {
			return nil, err
		}
		args, _ := json.Marshal(map[string]any{"path": rel})
		return &outcome{Value: out, AuditArgs: args}, nil
	})
	if err != nil {
		return nil, err
	}
	if res.Replayed {
		return res, nil
	}
	cause := removeWorkspacePath(ctx, dir, rel)
	if cause != nil && s.d.Logger != nil {
		s.d.Logger.WarnContext(ctx, "删除工作区文件失败，已登记由维护任务重试", "user", me, "path", rel, "err", cause)
	}
	if err := s.finishFileCleanup(context.WithoutCancel(ctx), me, rel, cause, 0); err != nil && s.d.Logger != nil {
		s.d.Logger.WarnContext(ctx, "更新待删除文件记录失败", "user", me, "path", rel, "err", err)
	}
	return result(out), nil
}
