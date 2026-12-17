package sandbox

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// initSpecEnv 是 re-exec init 模式的隐藏环境变量：内容是 base64(JSON(initSpec))。
// 不引入任何 CLI 参数，保持 `zeokeel` 子命令表与参数完全兼容（20.2 任务要求）。
const initSpecEnv = "ZEOKEEL_SANDBOX_INIT_SPEC"

// initSpec 是父进程传给 init 子进程的完整执行规格（经环境变量传递，不落盘、不暴露给用户命令）。
type initSpec struct {
	Version      int      `json:"version"`
	RootfsDir    string   `json:"rootfsDir"`
	WorkspaceDir string   `json:"workspaceDir"`
	UpperDir     string   `json:"upperDir"`
	WorkDirHost  string   `json:"workDirHost"`
	RootMountDir string   `json:"rootMountDir"`
	Command      []string `json:"command"`
	Env          []string `json:"env"`
	WorkDir      string   `json:"workDir"`
	Hostname     string   `json:"hostname"`
	TmpfsMB      int      `json:"tmpfsMb"`
	MountSysfs   bool     `json:"mountSysfs"`
	HostUID      uint32   `json:"hostUid"`
	HostGID      uint32   `json:"hostGid"`
	SyncFD       int      `json:"syncFd"`
	StatusFD     int      `json:"statusFd"`
	// Bridge 是可选 zeokeel-call 桥注入信息（20.3.11）：任务专属 socket 宿主路径 + token；nil 表示不注入桥。
	Bridge *initBridgeSpec `json:"bridge,omitempty"`
	// Network 是可选强制出网网络规划（task-20）：init 据此用 netlink 配置 guest veth 地址与默认路由；nil 表示不配置。
	Network *NetPlan `json:"network,omitempty"`
	// View 是本次执行的资源视图（ADR-268）：可见 CPU 与内存上限；nil 表示不覆盖（显示宿主值）。
	View *ResourceView `json:"view,omitempty"`
	// ReadOnly 是只读挂载（ADR-385）；init 在 pivot_root 之前完成。
	ReadOnly []ReadOnlyMount `json:"readOnlyMounts,omitempty"`
}

// initBridgeSpec 是 initSpec 中桥注入的 JSON 子结构（由 ExecRequest.Bridge 转换而来）。
type initBridgeSpec struct {
	TaskID         string `json:"taskId"`
	SocketHostPath string `json:"socketHostPath"`
	Token          string `json:"token"`
}

func initBridgeOf(b *BridgeMount) *initBridgeSpec {
	if b == nil {
		return nil
	}
	return &initBridgeSpec{TaskID: b.TaskID, SocketHostPath: b.SocketHostPath, Token: b.Token}
}

func (b *initBridgeSpec) toBridgeMount() *BridgeMount {
	if b == nil {
		return nil
	}
	return &BridgeMount{TaskID: b.TaskID, SocketHostPath: b.SocketHostPath, Token: b.Token}
}

// encodeInitSpec 编码 init 规格（JSON + base64）。
func encodeInitSpec(spec initSpec) (string, error) {
	b, err := json.Marshal(spec)
	if err != nil {
		return "", fmt.Errorf("编码 init 规格失败: %w", err)
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// decodeInitSpec 解码并基本校验 init 规格。
func decodeInitSpec(raw string) (initSpec, error) {
	var spec initSpec
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return spec, fmt.Errorf("init 规格 base64 解码失败: %w", err)
	}
	if err := json.Unmarshal(b, &spec); err != nil {
		return spec, fmt.Errorf("init 规格 JSON 解码失败: %w", err)
	}
	if spec.Version != 1 {
		return spec, fmt.Errorf("不支持的 init 规格版本: %d", spec.Version)
	}
	for name, p := range map[string]string{
		"rootfsDir": spec.RootfsDir, "workspaceDir": spec.WorkspaceDir, "upperDir": spec.UpperDir,
		"workDirHost": spec.WorkDirHost, "rootMountDir": spec.RootMountDir,
	} {
		if p == "" || strings.ContainsRune(p, 0) || !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return spec, fmt.Errorf("init 规格 %s 非法: %q", name, p)
		}
	}
	if len(spec.Command) == 0 || spec.Command[0] == "" {
		return spec, fmt.Errorf("init 规格 command 为空")
	}
	if spec.SyncFD != 3 || spec.StatusFD != 4 {
		return spec, fmt.Errorf("init 规格 fd 约定不符: sync=%d status=%d", spec.SyncFD, spec.StatusFD)
	}
	if spec.HostUID == 0 || spec.HostGID == 0 {
		return spec, fmt.Errorf("init 规格 host uid/gid 不能为 0")
	}
	if err := validateHostname(spec.Hostname); err != nil {
		return spec, err
	}
	if spec.WorkDir == "" || !filepath.IsAbs(spec.WorkDir) || filepath.Clean(spec.WorkDir) != spec.WorkDir {
		return spec, fmt.Errorf("init 规格 workDir 非法: %q", spec.WorkDir)
	}
	if spec.TmpfsMB <= 0 {
		return spec, fmt.Errorf("init 规格 tmpfsMb 非法: %d", spec.TmpfsMB)
	}
	if err := validateBridgeFields(spec.Bridge.toBridgeMount()); err != nil {
		return spec, fmt.Errorf("init 规格 bridge 非法: %w", err)
	}
	if err := validateNetworkSpec(spec.Network); err != nil {
		return spec, fmt.Errorf("init 规格 network 非法: %w", err)
	}
	if err := validateReadOnlyMountFields(spec.ReadOnly); err != nil {
		return spec, fmt.Errorf("init 规格 readOnlyMounts 非法: %w", err)
	}
	return spec, nil
}
