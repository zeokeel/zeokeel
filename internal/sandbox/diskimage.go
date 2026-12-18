package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// 每用户磁盘镜像（ADR-269）：磁盘配额由文件系统强制，沙箱内 df 显示配额。
//
// 布局：users/.disks/<user>.img 是稀疏 ext4 镜像，loop 挂载在 users/<user> 本身（nosuid,nodev），
// workspace 与全部会话 upper 都在镜像内；目录布局、数据库列不变。loop 设备用 LOOP_CONFIGURE +
// LO_FLAGS_AUTOCLEAR 自行管理（不依赖 losetup / mount），卸载即自动释放。
// 懒挂载：Prepare/Exec/DestroySession/DestroyWorkspace 需要用户目录时确保已挂载（平台重启后首次使用重新挂载），
// 挂载常驻直到镜像删除。镜像只能在一台宿主上使用（users_dir 跨宿主共享时必须用 measure）。

// 磁盘配额模式。
const (
	DiskModeAuto    = "auto"    // 能用 loop 与 e2fsprogs 时 image，否则 measure（配置层默认；库零值等同 measure）
	DiskModeImage   = "image"   // 每用户 ext4 镜像（硬限制）
	DiskModeMeasure = "measure" // 平台周期测量（软限制，ADR-188）
)

// DisksDirName 是 users_dir 下存放用户磁盘镜像的目录名（root 0700，沙箱不可见）。
const DisksDirName = ".disks"

const (
	diskMiB = int64(1 << 20)
	// diskSizeTolerance：可见容量与目标相差不超过 1MB 视为已达到。
	diskSizeTolerance = diskMiB
	// probeImageBytes：auto 探测用试验镜像大小。
	probeImageBytes = 8 * diskMiB
)

// validateDiskMode 校验配置值（空串等同 auto）。
func validateDiskMode(m string) error {
	switch m {
	case "", DiskModeAuto, DiskModeImage, DiskModeMeasure:
		return nil
	}
	return fmt.Errorf("runtime.disk.mode 仅支持 auto/image/measure，当前 %q", m)
}

// resolveDiskMode 由配置与探测结果得出生效模式与业务化说明。
func resolveDiskMode(requested string, probeErr error) (string, string) {
	switch requested {
	case "":
		return DiskModeMeasure, "磁盘配额为软限制（未配置 runtime.disk.mode）"
	case DiskModeMeasure:
		return DiskModeMeasure, "已配置 runtime.disk.mode=measure：磁盘配额为软限制（平台周期测量，执行前超限拒绝）"
	case DiskModeImage:
		if probeErr != nil {
			return DiskModeMeasure, "已配置 runtime.disk.mode=image 但磁盘镜像不可用，已退回软限制：" + probeErr.Error()
		}
		return DiskModeImage, "硬限制：每用户磁盘镜像（写满返回「磁盘空间不足」，沙箱内 df 显示配额）"
	default:
		if probeErr != nil {
			return DiskModeMeasure, "磁盘配额为软限制（本机不能使用磁盘镜像：" + probeErr.Error() + "）"
		}
		return DiskModeImage, "硬限制：每用户磁盘镜像（写满返回「磁盘空间不足」，沙箱内 df 显示配额）"
	}
}

// diskResizeAction 是配额变化时对镜像的处理。
type diskResizeAction int

const (
	resizeNone   diskResizeAction = iota // 已一致
	resizeGrow                           // 在线扩容
	resizeShrink                         // 离线缩小
	resizeDefer                          // 有命令在执行，下次再缩
	resizeRefuse                         // 用量超过新上限，不缩
)

// shrinkMargin 是缩小时要求的空闲余量（max(8MB, 5%)），给元数据与正在写入的文件留空间。
func shrinkMargin(want int64) int64 {
	m := want / 20
	if m < 8*diskMiB {
		m = 8 * diskMiB
	}
	return m
}

// planDiskResize 判定配额变化的处理方式；visible/want/used 均为字节。
func planDiskResize(visible, want, used int64, busy bool) (diskResizeAction, string) {
	switch {
	case want > visible+diskSizeTolerance:
		return resizeGrow, ""
	case want >= visible-diskSizeTolerance:
		return resizeNone, ""
	}
	if used > want-shrinkMargin(want) {
		return resizeRefuse, fmt.Sprintf("磁盘上限调小未生效：已用 %d MB，超过新上限 %d MB（需留出余量），请先清理文件；当前仍按 %d MB",
			(used+diskMiB-1)/diskMiB, want/diskMiB, visible/diskMiB)
	}
	if busy {
		return resizeDefer, "磁盘上限调小将在没有命令执行时生效"
	}
	return resizeShrink, ""
}

// fitImageFileSize 返回让可见容量达到 want 所需的镜像文件大小（补偿 ext4 元数据开销，4KB 对齐）。
func fitImageFileSize(fileBytes, visible, want int64) int64 {
	if visible >= want-diskSizeTolerance {
		return fileBytes
	}
	n := fileBytes + (want - visible)
	return (n + 4095) &^ 4095
}

// mountSourceAt 在 mountinfo 文本中查找挂载点恰为 target 的最后一条记录，返回挂载源。
func mountSourceAt(mountinfo, target string) (string, bool) {
	src, ok := "", false
	for _, ln := range strings.Split(mountinfo, "\n") {
		mp, s, good := parseMountInfoLine(ln)
		if good && mp == target {
			src, ok = s, true
		}
	}
	return src, ok
}

// mountPointsUnder 返回 base 的直接子目录中作为挂载点的路径（每用户镜像挂载点）。
func mountPointsUnder(mountinfo, base string) []string {
	var out []string
	seen := map[string]bool{}
	for _, ln := range strings.Split(mountinfo, "\n") {
		mp, src, good := parseMountInfoLine(ln)
		if !good || filepath.Dir(mp) != base || seen[mp] || !strings.HasPrefix(src, "/dev/loop") {
			continue
		}
		seen[mp] = true
		out = append(out, mp)
	}
	return out
}

// parseMountInfoLine 解析 /proc/self/mountinfo 一行：返回挂载点与挂载源（处理 \040 等八进制转义）。
func parseMountInfoLine(ln string) (mountPoint, source string, ok bool) {
	f := strings.Fields(ln)
	if len(f) < 10 {
		return "", "", false
	}
	sep := -1
	for i := 6; i < len(f); i++ {
		if f[i] == "-" {
			sep = i
			break
		}
	}
	if sep < 0 || sep+2 >= len(f) {
		return "", "", false
	}
	return unescapeMountField(f[4]), unescapeMountField(f[sep+2]), true
}

func unescapeMountField(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// DiskUsage 是用户磁盘镜像的 statfs 用量（字节）。
type DiskUsage struct {
	TotalBytes int64
	UsedBytes  int64
	AvailBytes int64
}

// diskManager 管理每用户磁盘镜像。
type diskManager struct {
	usersDir  string
	disksDir  string
	requested string

	probeOnce sync.Once
	mode      string
	reason    string

	locks *keyedLocks

	mu       sync.Mutex
	fallback map[string]string // 用户 → 本进程内退回 measure 的原因（迁移失败、镜像被别处挂载等）
	notices  map[string][]string
	active   map[string]int // 用户 → 执行中的命令数（缩小/迁移需要空闲）
}

func newDiskManager(usersDir, requested string) *diskManager {
	return &diskManager{
		usersDir:  usersDir,
		disksDir:  filepath.Join(usersDir, DisksDirName),
		requested: requested,
		locks:     newKeyedLocks(),
		fallback:  map[string]string{},
		notices:   map[string][]string{},
		active:    map[string]int{},
	}
}

func (d *diskManager) imagePath(userID string) (string, error) {
	if err := validatePathID("user", userID); err != nil {
		return "", err
	}
	return safeJoin(d.disksDir, userID+".img")
}

// effective 返回生效模式（首次调用时探测一次）。
func (d *diskManager) effective() (string, string) {
	d.probeOnce.Do(func() {
		var perr error
		if d.requested == DiskModeAuto || d.requested == DiskModeImage {
			perr = d.probe(context.Background())
		}
		d.mode, d.reason = resolveDiskMode(d.requested, perr)
	})
	return d.mode, d.reason
}

// userMode 返回某用户当前实际使用的模式（镜像模式下可能因迁移失败等原因对个别用户退回 measure）。
func (d *diskManager) userMode(userID string) string {
	mode, _ := d.effective()
	if mode != DiskModeImage {
		return DiskModeMeasure
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.fallback[userID]; ok {
		return DiskModeMeasure
	}
	return DiskModeImage
}

func (d *diskManager) addNotice(userID, msg string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.notices[userID] = append(d.notices[userID], msg)
}

func (d *diskManager) takeNotices(userID string) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := d.notices[userID]
	delete(d.notices, userID)
	return n
}

func (d *diskManager) setFallback(userID, reason string) {
	d.mu.Lock()
	d.fallback[userID] = reason
	d.mu.Unlock()
	d.addNotice(userID, "磁盘配额暂按软限制执行："+reason)
}

func (d *diskManager) markActive(userID string, delta int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.active[userID] += delta
	if d.active[userID] <= 0 {
		delete(d.active, userID)
	}
}

func (d *diskManager) busy(userID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.active[userID] > 0
}

// probe 探测本机能否使用磁盘镜像：loop-control、e2fsprogs、试验镜像挂载/卸载。
func (d *diskManager) probe(ctx context.Context) error {
	if err := ensureLoopControlNode(); err != nil {
		return err
	}
	f, err := os.OpenFile("/dev/loop-control", os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("无法打开 /dev/loop-control（容器需放行 loop 设备）: %w", err)
	}
	_ = f.Close()
	var missing []string
	for _, tool := range []string{"mkfs.ext4", "resize2fs", "e2fsck"} {
		if _, err := lookTool(tool); err != nil {
			missing = append(missing, tool)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("缺少 %s（安装 e2fsprogs）", strings.Join(missing, "、"))
	}
	if err := d.ensureDisksDir(); err != nil {
		return err
	}
	img := filepath.Join(d.disksDir, ".probe.img")
	mnt := filepath.Join(d.disksDir, ".probe-mnt")
	defer func() {
		_ = unix.Unmount(mnt, 0)
		_ = os.Remove(mnt)
		_ = os.Remove(img)
	}()
	if err := createSparseImage(ctx, img, probeImageBytes); err != nil {
		return err
	}
	if err := os.MkdirAll(mnt, 0o700); err != nil {
		return fmt.Errorf("创建试验挂载点失败: %w", err)
	}
	if err := attachAndMount(img, mnt); err != nil {
		return err
	}
	if err := unix.Unmount(mnt, 0); err != nil {
		return fmt.Errorf("卸载试验镜像失败: %w", err)
	}
	return nil
}

func (d *diskManager) ensureDisksDir() error {
	if err := os.MkdirAll(d.disksDir, 0o700); err != nil {
		return fmt.Errorf("创建磁盘镜像目录 %q 失败: %w", d.disksDir, err)
	}
	fi, err := os.Lstat(d.disksDir)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w：磁盘镜像目录 %q 不是真实目录", ErrPathEscape, d.disksDir)
	}
	return os.Chmod(d.disksDir, 0o700)
}

// lookTool 在 PATH 与常见 sbin 目录中查找 e2fsprogs 工具（服务进程的 PATH 可能不含 /sbin）。
func lookTool(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, dir := range []string{"/usr/sbin", "/sbin", "/usr/local/sbin"} {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode().Perm()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("找不到 %s", name)
}

func runTool(ctx context.Context, name string, args ...string) error {
	p, err := lookTool(name)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cctx, p, args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s 失败: %w: %s", name, strings.Join(args, " "), err, truncateForError(strings.TrimSpace(string(out)), 300))
	}
	return nil
}

// createSparseImage 建稀疏文件并格式化为 ext4（不保留 root 块，延迟初始化 inode 表）。
func createSparseImage(ctx context.Context, img string, size int64) error {
	f, err := os.OpenFile(img, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("创建磁盘镜像 %q 失败: %w", img, err)
	}
	terr := f.Truncate(size)
	cerr := f.Close()
	if terr != nil || cerr != nil {
		_ = os.Remove(img)
		return fmt.Errorf("设置磁盘镜像大小失败: %w", errors.Join(terr, cerr))
	}
	if err := runTool(ctx, "mkfs.ext4", "-q", "-F", "-m", "0", "-L", "zeokeel-user",
		"-E", "lazy_itable_init=1,lazy_journal_init=1,root_owner=0:0", img); err != nil {
		_ = os.Remove(img)
		return err
	}
	return nil
}

// attachAndMount 把镜像接到空闲 loop 设备（AUTOCLEAR）并以 ext4 nosuid,nodev 挂到 target。
func attachAndMount(img, target string) error {
	imgF, err := os.OpenFile(img, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("打开磁盘镜像失败: %w", err)
	}
	defer imgF.Close()
	if err := ensureLoopControlNode(); err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		ctl, err := os.OpenFile("/dev/loop-control", os.O_RDWR, 0)
		if err != nil {
			return fmt.Errorf("打开 /dev/loop-control 失败: %w", err)
		}
		n, err := unix.IoctlRetInt(int(ctl.Fd()), unix.LOOP_CTL_GET_FREE)
		_ = ctl.Close()
		if err != nil {
			return fmt.Errorf("分配空闲 loop 设备失败: %w", err)
		}
		dev := "/dev/loop" + strconv.Itoa(n)
		if _, serr := os.Stat(dev); errors.Is(serr, os.ErrNotExist) {
			// 容器 /dev 可能没有动态创建的节点：自行建块设备节点（主设备号 7）。
			_ = unix.Mknod(dev, unix.S_IFBLK|0o660, int(unix.Mkdev(7, uint32(n))))
		}
		loopF, err := os.OpenFile(dev, os.O_RDWR, 0)
		if err != nil {
			lastErr = fmt.Errorf("打开 %s 失败: %w", dev, err)
			continue
		}
		cfg := unix.LoopConfig{Fd: uint32(imgF.Fd())}
		cfg.Info.Flags = unix.LO_FLAGS_AUTOCLEAR
		copy(cfg.Info.File_name[:], img)
		if err := unix.IoctlLoopConfigure(int(loopF.Fd()), &cfg); err != nil {
			_ = loopF.Close()
			lastErr = fmt.Errorf("配置 %s 失败: %w", dev, err)
			if errors.Is(err, unix.EBUSY) {
				continue // 与其它进程抢到同一设备：重试
			}
			return lastErr
		}
		// 先挂载再关闭 loop fd：AUTOCLEAR 在最后一个引用释放时解绑，挂载持有引用。
		merr := unix.Mount(dev, target, "ext4", unix.MS_NOSUID|unix.MS_NODEV, "")
		_ = loopF.Close()
		if merr != nil {
			return fmt.Errorf("挂载磁盘镜像到 %q 失败: %w", target, merr)
		}
		return nil
	}
	return lastErr
}

// imageAttached 报告镜像是否已接在任一 loop 设备上（同机另一实例或残留）。
func imageAttached(img string) (string, bool) {
	matches, _ := filepath.Glob("/sys/block/loop*/loop/backing_file")
	for _, m := range matches {
		b, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(b)) == img {
			return "/dev/" + filepath.Base(filepath.Dir(filepath.Dir(m))), true
		}
	}
	return "", false
}

func readMountInfoText() string {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return ""
	}
	return string(b)
}

func statfsUsage(path string) (DiskUsage, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return DiskUsage{}, err
	}
	bs := int64(st.Bsize)
	total := int64(st.Blocks) * bs
	return DiskUsage{TotalBytes: total, UsedBytes: total - int64(st.Bfree)*bs, AvailBytes: int64(st.Bavail) * bs}, nil
}

// mountedDev 返回用户目录上挂着的本镜像的 loop 设备（未挂载返回 false）。
func (d *diskManager) mountedDev(userDir string) (string, bool) {
	src, ok := mountSourceAt(readMountInfoText(), userDir)
	if !ok || !strings.HasPrefix(src, "/dev/loop") {
		return "", false
	}
	return src, true
}

// ensure 确保用户镜像存在、已挂载在 userDir，且大小与 wantMB 一致（必要时扩容/缩小/迁移）。
// 返回错误表示本用户本次无法使用镜像（调用方退回 measure，不阻断命令）。
func (d *diskManager) ensure(ctx context.Context, userID, userDir string, wantMB int) error {
	if d.userMode(userID) != DiskModeImage {
		return nil
	}
	release, err := d.locks.lock(ctx, userID)
	if err != nil {
		return err
	}
	defer release()
	img, err := d.imagePath(userID)
	if err != nil {
		return err
	}
	want := int64(wantMB) * diskMiB
	if dev, ok := d.mountedDev(userDir); ok {
		return d.resize(ctx, userID, img, dev, userDir, want)
	}
	if err := d.ensureDisksDir(); err != nil {
		return err
	}
	if dev, ok := imageAttached(img); ok {
		d.setFallback(userID, fmt.Sprintf("磁盘镜像已在别处挂载（%s，可能是同机另一个实例），不能重复挂载", dev))
		return fmt.Errorf("磁盘镜像已被 %s 使用", dev)
	}
	created := false
	if _, err := os.Stat(img); errors.Is(err, os.ErrNotExist) {
		if err := createSparseImage(ctx, img, want); err != nil {
			d.setFallback(userID, "创建磁盘镜像失败："+err.Error())
			return err
		}
		created = true
	}
	// 用户目录已有内容（升级前的数据，或退回 measure 期间写入的数据）：先拷入镜像，成功后再挂到原位。
	if nonEmptyDir(userDir) {
		if d.busy(userID) {
			if created {
				_ = os.Remove(img)
			}
			return errors.New("该用户有命令正在执行，推迟迁移")
		}
		if err := d.migrate(ctx, userID, img, userDir); err != nil {
			if created {
				_ = os.Remove(img)
			}
			d.setFallback(userID, "已有工作区数据迁入磁盘镜像失败（原数据保持不变）："+err.Error())
			return err
		}
	}
	if err := os.MkdirAll(userDir, 0o711); err != nil {
		return fmt.Errorf("创建用户目录失败: %w", err)
	}
	if err := attachAndMount(img, userDir); err != nil {
		d.setFallback(userID, err.Error())
		return err
	}
	if err := os.Chmod(userDir, 0o711); err != nil {
		return fmt.Errorf("设置用户目录权限失败: %w", err)
	}
	dev, _ := d.mountedDev(userDir)
	return d.resize(ctx, userID, img, dev, userDir, want)
}

func nonEmptyDir(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	names, _ := f.Readdirnames(2)
	for _, n := range names {
		if n != "lost+found" {
			return true
		}
	}
	return false
}

// migrate 把 userDir 的现有内容拷入镜像（临时挂载点），成功后把原目录改名备份并删除，userDir 留空待挂载。
func (d *diskManager) migrate(ctx context.Context, userID, img, userDir string) error {
	tmp := filepath.Join(d.disksDir, ".mnt-"+userID)
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return fmt.Errorf("创建迁移挂载点失败: %w", err)
	}
	defer func() { _ = os.Remove(tmp) }()
	if err := attachAndMount(img, tmp); err != nil {
		return err
	}
	// 先按目标大小补足元数据开销，避免「旧数据刚好等于配额」时因 ext4 开销而拷不下。
	if dev, ok := d.mountedDev(tmp); ok {
		_ = d.grow(ctx, img, dev, tmp, 0)
	}
	cpErr := runTool(ctx, "cp", "-a", "--sparse=auto", userDir+"/.", tmp+"/")
	uerr := unix.Unmount(tmp, 0)
	if cpErr != nil {
		return fmt.Errorf("拷贝已有数据失败: %w", cpErr)
	}
	if uerr != nil {
		return fmt.Errorf("卸载迁移挂载点失败: %w", uerr)
	}
	backup := filepath.Join(d.disksDir, fmt.Sprintf("%s.premigrate-%d", userID, time.Now().Unix()))
	if err := os.Rename(userDir, backup); err != nil {
		return fmt.Errorf("备份原用户目录失败: %w", err)
	}
	if err := os.Mkdir(userDir, 0o711); err != nil {
		_ = os.Rename(backup, userDir)
		return fmt.Errorf("重建用户目录失败: %w", err)
	}
	// 数据已在镜像中：删除备份（失败只留下备份目录，不影响使用）。
	if err := os.RemoveAll(backup); err != nil {
		d.addNotice(userID, "迁移后删除旧目录失败（不影响使用，可手动删除 "+backup+"）")
	}
	return nil
}

// grow 在线扩容：把镜像文件补足到可见容量达到 want（want=0 表示只补偿当前文件大小的元数据开销）。
func (d *diskManager) grow(ctx context.Context, img, dev, mnt string, want int64) error {
	target := want
	if target == 0 {
		fi, err := os.Stat(img)
		if err != nil {
			return err
		}
		target = fi.Size()
	}
	// 略低于目标（64KB）：resize2fs 新增块组的元数据开销小于按比例估算，瞄准目标本身会略微超出，df -m 向上取整后显示 +1MB。
	target -= 64 << 10
	for i := 0; i < 3; i++ {
		fi, err := os.Stat(img)
		if err != nil {
			return err
		}
		u, err := statfsUsage(mnt)
		if err != nil {
			return err
		}
		size := fitImageFileSize(fi.Size(), u.TotalBytes, target)
		if size == fi.Size() {
			return nil
		}
		if err := os.Truncate(img, size); err != nil {
			return fmt.Errorf("扩大磁盘镜像文件失败: %w", err)
		}
		if err := loopSetCapacity(dev); err != nil {
			return err
		}
		if err := runTool(ctx, "resize2fs", dev); err != nil {
			return err
		}
	}
	return nil
}

func loopSetCapacity(dev string) error {
	f, err := os.OpenFile(dev, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("打开 %s 失败: %w", dev, err)
	}
	defer f.Close()
	if _, err := unix.IoctlRetInt(int(f.Fd()), unix.LOOP_SET_CAPACITY); err != nil {
		return fmt.Errorf("刷新 %s 容量失败: %w", dev, err)
	}
	return nil
}

// resize 按 want 调整已挂载镜像：变大在线扩容；变小在空闲且用量允许时离线缩小，否则告警保持原大小。
func (d *diskManager) resize(ctx context.Context, userID, img, dev, userDir string, want int64) error {
	u, err := statfsUsage(userDir)
	if err != nil {
		return fmt.Errorf("读取磁盘镜像用量失败: %w", err)
	}
	action, msg := planDiskResize(u.TotalBytes, want, u.UsedBytes, d.busy(userID))
	switch action {
	case resizeGrow:
		if err := d.grow(ctx, img, dev, userDir, want); err != nil {
			d.addNotice(userID, "磁盘上限调大未生效："+err.Error())
		}
	case resizeShrink:
		if err := d.shrink(ctx, img, userDir, want); err != nil {
			d.addNotice(userID, "磁盘上限调小未生效："+err.Error())
			if _, ok := d.mountedDev(userDir); !ok {
				// 缩小中途失败且已卸载：重新挂上（数据完好，按原大小）
				if merr := attachAndMount(img, userDir); merr != nil {
					d.setFallback(userID, "重新挂载磁盘镜像失败："+merr.Error())
					return merr
				}
			}
		}
	case resizeRefuse, resizeDefer:
		d.addNotice(userID, msg)
	}
	return nil
}

// shrink 离线缩小：卸载 → e2fsck → resize2fs 到目标 → 截断 → 重新挂载并补偿元数据开销。
func (d *diskManager) shrink(ctx context.Context, img, userDir string, want int64) error {
	fi, err := os.Stat(img)
	if err != nil {
		return err
	}
	u, err := statfsUsage(userDir)
	if err != nil {
		return err
	}
	overhead := fi.Size() - u.TotalBytes
	if overhead < 0 {
		overhead = 0
	}
	// 元数据开销大致与文件大小成正比：按比例估算后再少 2%，保证缩小后可见容量不超过目标，再在线补足到目标。
	newSize := want + overhead*want/fi.Size() - want/50
	newSize = (newSize + 4095) &^ 4095
	if err := unix.Unmount(userDir, 0); err != nil {
		return fmt.Errorf("卸载磁盘镜像失败（仍在使用）: %w", err)
	}
	// AUTOCLEAR：等待 loop 解绑后才能离线操作镜像。
	for i := 0; i < 50; i++ {
		if _, ok := imageAttached(img); !ok {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, ok := imageAttached(img); ok {
		return errors.New("磁盘镜像仍被占用，稍后再试")
	}
	if err := runTool(ctx, "e2fsck", "-f", "-p", img); err != nil {
		return err
	}
	if err := runTool(ctx, "resize2fs", img, strconv.FormatInt(newSize/1024, 10)+"K"); err != nil {
		return err
	}
	if err := os.Truncate(img, newSize); err != nil {
		return fmt.Errorf("截断磁盘镜像失败: %w", err)
	}
	if err := attachAndMount(img, userDir); err != nil {
		return err
	}
	dev, _ := d.mountedDev(userDir)
	return d.grow(ctx, img, dev, userDir, want)
}

// mountExisting 若用户镜像已存在但未挂载则挂上（不调整大小、不迁移）；供删除会话/工作区前使用。
func (d *diskManager) mountExisting(ctx context.Context, userID, userDir string) error {
	if d.userMode(userID) != DiskModeImage {
		return nil
	}
	img, err := d.imagePath(userID)
	if err != nil {
		return err
	}
	if _, err := os.Stat(img); err != nil {
		return nil
	}
	release, err := d.locks.lock(ctx, userID)
	if err != nil {
		return err
	}
	defer release()
	if _, ok := d.mountedDev(userDir); ok {
		return nil
	}
	if _, ok := imageAttached(img); ok {
		return errors.New("磁盘镜像已在别处挂载")
	}
	if nonEmptyDir(userDir) {
		return errors.New("用户目录在镜像挂载前已有内容，交由下次执行迁移")
	}
	if err := os.MkdirAll(userDir, 0o711); err != nil {
		return err
	}
	return attachAndMount(img, userDir)
}

// removeImageIfIdle 在镜像内已无会话目录时卸载并删除镜像（工作区已删除后调用）。
func (d *diskManager) removeImageIfIdle(ctx context.Context, userID, userDir string) error {
	img, err := d.imagePath(userID)
	if err != nil {
		return err
	}
	if _, err := os.Stat(img); err != nil {
		return nil
	}
	release, err := d.locks.lock(ctx, userID)
	if err != nil {
		return err
	}
	defer release()
	if nonEmptyDir(filepath.Join(userDir, "sessions")) || d.busy(userID) {
		return nil
	}
	if _, ok := d.mountedDev(userDir); ok {
		if err := unix.Unmount(userDir, 0); err != nil {
			return fmt.Errorf("卸载磁盘镜像失败: %w", err)
		}
	}
	if err := os.Remove(img); err != nil {
		return fmt.Errorf("删除磁盘镜像失败: %w", err)
	}
	return nil
}

// releaseAll 卸载本 users_dir 下全部用户镜像挂载（测试与停机清理；正常运行不需要）。
func (d *diskManager) releaseAll() error {
	var errs []error
	for _, mp := range mountPointsUnder(readMountInfoText(), filepath.Clean(d.usersDir)) {
		if err := unix.Unmount(mp, 0); err != nil {
			errs = append(errs, fmt.Errorf("卸载 %s: %w", mp, err))
		}
	}
	return errors.Join(errs...)
}

// usage 返回用户镜像的 statfs 用量；未使用镜像（measure 或未挂载）返回 false。
func (d *diskManager) usage(userID, userDir string) (DiskUsage, bool) {
	if d.userMode(userID) != DiskModeImage {
		return DiskUsage{}, false
	}
	if _, ok := d.mountedDev(userDir); !ok {
		return DiskUsage{}, false
	}
	u, err := statfsUsage(userDir)
	if err != nil {
		return DiskUsage{}, false
	}
	return u, true
}

// DiskMode 返回生效的磁盘配额模式（image / measure；首次调用时探测）。
func (m *Manager) DiskMode() string {
	mode, _ := m.disks.effective()
	return mode
}

// DiskModeReason 返回磁盘配额模式的业务化说明（软限制时含原因）。
func (m *Manager) DiskModeReason() string {
	_, r := m.disks.effective()
	return r
}

// DiskUsage 返回用户磁盘镜像的用量；ok=false 表示该用户未使用镜像（调用方按 measure 测量）。
func (m *Manager) DiskUsage(userID string) (DiskUsage, bool) {
	userDir, err := safeJoin(m.cfg.UsersDir, userID)
	if err != nil || validatePathID("user", userID) != nil {
		return DiskUsage{}, false
	}
	return m.disks.usage(userID, userDir)
}

// ReleaseDisks 卸载本 users_dir 下全部用户磁盘镜像（测试与停机清理）。
func (m *Manager) ReleaseDisks(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return m.disks.releaseAll()
}

// EnsureUserDisk 在平台直接读写员工工作区之前确保其磁盘镜像已挂载（ADR-299，懒挂载）：
// measure 模式或镜像尚不存在时为空操作；镜像存在但无法挂载时返回错误（调用方据此拒绝写入）。
func (m *Manager) EnsureUserDisk(ctx context.Context, userID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validatePathID("user", userID); err != nil {
		return err
	}
	userDir, err := safeJoin(m.cfg.UsersDir, userID)
	if err != nil {
		return err
	}
	return m.disks.mountExisting(ctx, userID, userDir)
}
