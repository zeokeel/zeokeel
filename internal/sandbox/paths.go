package sandbox

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// 路径逃逸与非法标识错误。
var (
	// ErrPathEscape 表示路径越出允许的根目录或包含非法路径成分。
	ErrPathEscape = errors.New("路径逃逸")
	// ErrInvalidID 表示用户/运行时/执行标识非法。
	ErrInvalidID = errors.New("标识非法")
)

var (
	// idRe 匹配可安全作为单级目录名的标识（UUID、ULID、数字 uid 等）；首字符必须为字母或数字，禁止点号开头。
	idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	// baseImageRe 匹配 rootfs 目录名：base_image_sha256（64 位小写十六进制）。
	baseImageRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// hostnameRe 匹配合法主机名（小写字母/数字/连字符/点，单标签 ≤ 63，整名 ≤ 63）。
	hostnameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
)

// Session 描述一次会话级运行时的标识与宿主 uid 映射（对应 platform.user_runtime 的关键列）。
//
// 目录布局（20.2.2）：users/<user>/workspace 为用户级持久目录（跨会话保留），
// users/<user>/sessions/<runtime>/upper 为会话级可写层（随运行时销毁）。
// 注意：布局中的 <user> 是稳定的用户标识（而非每会话变化的 host_uid）——workspace 必须跨会话保留，
// 而同一用户的不同会话使用不同 host_uid（20.2.2 uid 池）。数据库列 workspace_dir/upper_dir 由本包
// SessionPaths 计算后由平台持久化。
type Session struct {
	UserID    string // 平台用户标识（作为 users/<user> 路径段）
	RuntimeID string // 会话级运行时标识（作为 sessions/<runtime> 路径段）
	BaseImage string // 基础镜像内容摘要（sha256，64 位小写十六进制）
	HostUID   uint32 // 映射到宿主的非特权 uid（20.2.2 uid 池）
	HostGID   uint32 // 映射到宿主的非特权 gid
	Limits    Limits // 资源限额（零值字段由调用方/Normalize 回填）
}

// Layout 是运行时目录布局策略（20.2.2）。
type Layout struct {
	RootfsDir string // 只读基础镜像目录
	UsersDir  string // 用户级持久目录与会话级目录的根
}

// SessionPaths 是一次会话运行时用到的宿主路径。
type SessionPaths struct {
	RootfsDir    string // rootfs/<base_image_sha256>（只读 lower）
	UserDir      string // users/<user>
	WorkspaceDir string // users/<user>/workspace（用户级持久，bind 到 /mnt/workspace）
	SessionDir   string // users/<user>/sessions/<runtime>（会话销毁时整目录删除）
	UpperDir     string // sessions/<runtime>/upper（会话级可写层）
}

// RootfsPath 返回基础镜像路径 rootfs/<base_image_sha256>。
func (l Layout) RootfsPath(baseImage string) (string, error) {
	if !baseImageRe.MatchString(baseImage) {
		return "", fmt.Errorf("%w：base_image 必须为 64 位小写十六进制 sha256，当前 %q", ErrInvalidID, baseImage)
	}
	return safeJoin(l.RootfsDir, baseImage)
}

// SessionPaths 计算会话运行时的全部宿主路径；任何标识非法或路径越界都返回错误。
func (l Layout) SessionPaths(s Session) (SessionPaths, error) {
	rootfs, err := l.RootfsPath(s.BaseImage)
	if err != nil {
		return SessionPaths{}, err
	}
	if err := validatePathID("user", s.UserID); err != nil {
		return SessionPaths{}, err
	}
	if err := validatePathID("runtime", s.RuntimeID); err != nil {
		return SessionPaths{}, err
	}
	userDir, err := safeJoin(l.UsersDir, s.UserID)
	if err != nil {
		return SessionPaths{}, err
	}
	workspace, err := safeJoin(l.UsersDir, s.UserID, "workspace")
	if err != nil {
		return SessionPaths{}, err
	}
	sessionDir, err := safeJoin(l.UsersDir, s.UserID, "sessions", s.RuntimeID)
	if err != nil {
		return SessionPaths{}, err
	}
	upper, err := safeJoin(l.UsersDir, s.UserID, "sessions", s.RuntimeID, "upper")
	if err != nil {
		return SessionPaths{}, err
	}
	return SessionPaths{
		RootfsDir:    rootfs,
		UserDir:      userDir,
		WorkspaceDir: workspace,
		SessionDir:   sessionDir,
		UpperDir:     upper,
	}, nil
}

// ExecDirs 返回某次执行专属的 overlay 挂载点与 workdir（在会话目录下，执行结束清理；upper 保留）。
// overlay 的 upper 为会话级共享，workdir 与挂载点必须按执行隔离，避免并发执行互相干扰。
func (p SessionPaths) ExecDirs(execID string) (root, work string, err error) {
	if err := validatePathID("exec", execID); err != nil {
		return "", "", err
	}
	base, err := safeJoin(p.SessionDir, "exec-"+execID)
	if err != nil {
		return "", "", err
	}
	root, err = safeJoin(base, "root")
	if err != nil {
		return "", "", err
	}
	work, err = safeJoin(base, "work")
	if err != nil {
		return "", "", err
	}
	return root, work, nil
}

// safeJoin 把若干单级路径成分安全地拼到绝对路径 base 下。
// 拒绝：相对 base、包含 NUL、绝对成分、包含分隔符或 "."/".." 的成分、以及任何拼后越出 base 的结果。
func safeJoin(base string, elems ...string) (string, error) {
	if base == "" || strings.ContainsRune(base, 0) || !filepath.IsAbs(base) {
		return "", fmt.Errorf("%w：base 目录必须为绝对路径，当前 %q", ErrPathEscape, base)
	}
	cleanBase := filepath.Clean(base)
	cur := cleanBase
	for _, e := range elems {
		if e == "" || strings.ContainsRune(e, 0) {
			return "", fmt.Errorf("%w：路径成分为空或含 NUL", ErrPathEscape)
		}
		if strings.ContainsAny(e, `/\`) {
			return "", fmt.Errorf("%w：路径成分 %q 不能包含分隔符", ErrPathEscape, e)
		}
		if e == "." || e == ".." {
			return "", fmt.Errorf("%w：路径成分 %q 非法", ErrPathEscape, e)
		}
		if filepath.IsAbs(e) || filepath.Clean(e) != e {
			return "", fmt.Errorf("%w：路径成分 %q 非法", ErrPathEscape, e)
		}
		cur = filepath.Join(cur, e)
	}
	rel, err := filepath.Rel(cleanBase, cur)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.HasPrefix(rel, "/") {
		return "", fmt.Errorf("%w：拼出的路径 %q 越出 base %q", ErrPathEscape, cur, cleanBase)
	}
	return cur, nil
}

func validatePathID(kind, v string) error {
	if v == "" {
		return fmt.Errorf("%w：%s 标识不能为空", ErrInvalidID, kind)
	}
	if !idRe.MatchString(v) {
		return fmt.Errorf("%w：%s 标识 %q 只能包含字母、数字、下划线与连字符（1-64 字符，且不能以符号开头）", ErrInvalidID, kind, v)
	}
	return nil
}

// validateHostname 校验 UTS 主机名（同时用于设置 sethostname，避免任意内容）。
func validateHostname(name string) error {
	if name == "" || len(name) > 63 || !hostnameRe.MatchString(name) {
		return fmt.Errorf("%w：主机名 %q 非法（应为小写字母/数字/连字符/点，≤63 字符）", ErrInvalidID, name)
	}
	return nil
}
