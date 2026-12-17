package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/zeokeel/zeokeel/internal/store"
)

// 后端名（files.backend 列与配置 files.backend）。
const (
	BackendLocal = "local"
	BackendS3    = "s3"
)

var (
	// ErrObjectNotFound 表示存储中没有该对象。
	ErrObjectNotFound = errors.New("存储中不存在该文件对象")
	// ErrPresignUnsupported 表示后端不支持预签名下载（本地磁盘），由服务端直接输出内容。
	ErrPresignUnsupported = errors.New("该存储后端不支持预签名下载")
)

var shaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ObjectKey 定位存储中的一个对象：同一应用内按内容哈希寻址（第 13.1.1 节）。
type ObjectKey struct {
	App    string
	SHA256 string // 小写十六进制
}

// Validate 校验应用 key 与哈希格式（键会拼入路径，必须防止穿越）。
func (k ObjectKey) Validate() error {
	if _, err := appDir(k.App); err != nil {
		return fmt.Errorf("文件对象键: %w", err)
	}
	if !shaRe.MatchString(k.SHA256) {
		return errors.New("文件对象键: sha256 必须是 64 位小写十六进制")
	}
	return nil
}

// rel 返回相对路径 apps/<key>/<sha256 前 2 位>/<sha256>；测试环境为 apps/<key>/test/…（第 6.20.4 节）。
func (k ObjectKey) rel() string {
	d, _ := appDir(k.App)
	return "apps/" + d + "/" + k.SHA256[:2] + "/" + k.SHA256
}

// appDir 返回应用引用在 apps/ 下的目录：正式版 <key>，测试环境 <key>/test（校验 key，防止路径穿越）。
// 正式版的维护逻辑按元数据逐个处理对象，不会触及 test/ 子目录；测试环境的附件随测试环境删除。
func appDir(ref string) (string, error) {
	key, env := store.SplitAppRef(ref)
	if err := store.ValidateAppKey(key); err != nil {
		return "", err
	}
	if env.IsTest() {
		return key + "/test", nil
	}
	return key, nil
}

// PresignOptions 是预签名下载 URL 的参数。
type PresignOptions struct {
	Filename    string
	ContentType string
	Inline      bool          // 预览（仅图片与 PDF，第 13.1.5 节）
	TTL         time.Duration // 0 表示 60 秒
}

// Store 是附件存储后端（第 13.1.1 节）：本地磁盘与 S3 兼容存储实现同一个接口。
type Store interface {
	Backend() string
	// Put 写入对象；body 长度必须等于 size，否则报错且不留下对象。同一键重复写入无害。
	Put(ctx context.Context, k ObjectKey, body io.ReadSeeker, size int64) error
	// Open 读取对象；不存在时返回 ErrObjectNotFound。
	Open(ctx context.Context, k ObjectKey) (io.ReadCloser, error)
	// Delete 物理删除对象；不存在时不报错。调用方必须持有 13.1.1 的 advisory lock 并确认无其他引用。
	Delete(ctx context.Context, k ObjectKey) error
	Exists(ctx context.Context, k ObjectKey) (bool, error)
	// PresignGet 返回预签名下载 URL；本地后端返回 ErrPresignUnsupported。
	PresignGet(ctx context.Context, k ObjectKey, o PresignOptions) (string, error)
}

// LocalStore 是本地磁盘后端：<dir>/apps/<key>/<sha256 前 2 位>/<sha256>。
// 多实例部署时 dir 必须是共享文件系统（第 13.1.1 节）。
type LocalStore struct {
	dir string
}

// NewLocalStore 创建本地后端（目录不存在时创建）。
func NewLocalStore(dir string) (*LocalStore, error) {
	if dir == "" {
		return nil, errors.New("files.local.dir 不能为空")
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("创建附件目录: %w", err)
	}
	return &LocalStore{dir: dir}, nil
}

// Backend 返回 local。
func (s *LocalStore) Backend() string { return BackendLocal }

func (s *LocalStore) path(k ObjectKey) string {
	return filepath.Join(s.dir, filepath.FromSlash(k.rel()))
}

// Put 先写入同目录的临时文件再原子改名。
func (s *LocalStore) Put(ctx context.Context, k ObjectKey, body io.ReadSeeker, size int64) error {
	if err := k.Validate(); err != nil {
		return err
	}
	p := s.path(k)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return fmt.Errorf("创建附件目录: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".upload-*")
	if err != nil {
		return fmt.Errorf("创建临时文件: %w", err)
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, io.LimitReader(ctxReader{ctx, body}, size+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("写入附件: %w", err)
	}
	if n != size {
		return fmt.Errorf("写入附件: 长度 %d 与声明的 %d 不符", n, size)
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return fmt.Errorf("写入附件: %w", err)
	}
	return nil
}

// Open 打开对象。
func (s *LocalStore) Open(_ context.Context, k ObjectKey) (io.ReadCloser, error) {
	if err := k.Validate(); err != nil {
		return nil, err
	}
	f, err := os.Open(s.path(k))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrObjectNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("读取附件: %w", err)
	}
	return f, nil
}

// Delete 删除对象。
func (s *LocalStore) Delete(_ context.Context, k ObjectKey) error {
	if err := k.Validate(); err != nil {
		return err
	}
	if err := os.Remove(s.path(k)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("删除附件: %w", err)
	}
	return nil
}

// Exists 报告对象是否存在。
func (s *LocalStore) Exists(_ context.Context, k ObjectKey) (bool, error) {
	if err := k.Validate(); err != nil {
		return false, err
	}
	_, err := os.Stat(s.path(k))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("检查附件: %w", err)
	}
	return true, nil
}

// PresignGet 本地后端不支持。
func (s *LocalStore) PresignGet(context.Context, ObjectKey, PresignOptions) (string, error) {
	return "", ErrPresignUnsupported
}

// ctxReader 在每次读取前检查取消。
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
