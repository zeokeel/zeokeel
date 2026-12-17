package bundle

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// v2 导出包（.zeokeel.tar.zst，第 15.2 节）：zstd 压缩的 tar。第一个条目是 manifest.json，第二个是 dsl.yaml
// （当前发布版本的原始多文档 YAML），之后按 manifest.entries 的顺序给出附件元数据、附件内容、各对象的数据
// （JSON Lines，每行一条记录）、multiref 中间表、自动编号计数器与附件关联。

// FormatV2 是 v2 导出包的格式标识。
var FormatV2 = brand.BundleFormat("v2")

// 固定条目名。
const (
	EntryManifestPath = "manifest.json"
	EntryDSLPath      = "dsl.yaml"
)

// 数据条目的种类。
const (
	EntryFiles   = "files"   // 附件元数据（JSON Lines）
	EntryBlob    = "blob"    // 附件内容（按 sha256）
	EntryTable   = "table"   // 对象数据（JSON Lines）
	EntryM2M     = "m2m"     // multiref 中间表（JSON Lines）
	EntryCounter = "counter" // 自动编号计数器（JSON Lines）
)

const (
	maxManifestBytes = 4 << 20
	maxDSLBytes      = MaxBytes
)

// Entry 是 manifest 中的一个数据条目。
type Entry struct {
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	ObjectID string `json:"objectId,omitempty"`
	FieldID  string `json:"fieldId,omitempty"`
	Name     string `json:"name,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	Rows     int64  `json:"rows,omitempty"`
}

// Manifest 是 v2 导出包的清单。
type Manifest struct {
	Format     string    `json:"format"`
	App        AppInfo   `json:"app"`
	APIGroup   string    `json:"apiGroup"`
	VersionNo  int       `json:"versionNo"`
	ExportedAt time.Time `json:"exportedAt"`
	Entries    []Entry   `json:"entries"`
}

// NewManifest 创建 v2 清单。
func NewManifest(key, name, apiGroup string, versionNo int, at time.Time, entries []Entry) *Manifest {
	return &Manifest{Format: FormatV2, App: AppInfo{Key: key, Name: name}, APIGroup: apiGroup, VersionNo: versionNo,
		ExportedAt: at.UTC(), Entries: entries}
}

// Bundle 返回该包的 v1 视图（只含 DSL）：用于改写组名与应用 key，以及生成 content 导入用的兼容包。
func (m *Manifest) Bundle(dslSource string) *Bundle {
	return &Bundle{Format: Format, App: m.App, APIGroup: m.APIGroup, VersionNo: m.VersionNo, ExportedAt: m.ExportedAt, DSL: dslSource}
}

// IsV2 根据开头的字节判断是否为 v2 导出包（zstd 帧魔数）。
func IsV2(prefix []byte) bool {
	return bytes.HasPrefix(prefix, []byte{0x28, 0xb5, 0x2f, 0xfd})
}

func checkPath(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, `\`) || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") ||
		p == EntryManifestPath || p == EntryDSLPath {
		return invalid("导出包条目名 %q 无效", p)
	}
	return nil
}

func (m *Manifest) check() error {
	if m.Format != FormatV2 {
		return invalid("不支持的导出包格式 %q（支持 %s、%s）", m.Format, FormatV2, Format)
	}
	return m.checkEntries()
}

func (m *Manifest) checkEntries() error {
	seen := map[string]bool{}
	for _, e := range m.Entries {
		if err := checkPath(e.Path); err != nil {
			return err
		}
		if seen[e.Path] {
			return invalid("导出包条目 %q 重复", e.Path)
		}
		seen[e.Path] = true
	}
	return nil
}

// Writer 写出 v2 导出包。先调用 WriteHead，再按清单顺序 Add 各条目，最后 Close。
type Writer struct {
	zw *zstd.Encoder
	tw *tar.Writer
	at time.Time
}

// NewWriter 创建写入 w 的 v2 导出包。
func NewWriter(w io.Writer) (*Writer, error) {
	zw, err := zstd.NewWriter(w)
	if err != nil {
		return nil, fmt.Errorf("创建 zstd 压缩: %w", err)
	}
	return &Writer{zw: zw, tw: tar.NewWriter(zw), at: time.Now()}, nil
}

// WriteHead 写入 manifest.json 与 dsl.yaml。
func (w *Writer) WriteHead(m *Manifest, dslSource string) error {
	if err := m.checkEntries(); err != nil {
		return err
	}
	w.at = m.ExportedAt
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := w.Add(EntryManifestPath, int64(len(b)), bytes.NewReader(b)); err != nil {
		return err
	}
	return w.Add(EntryDSLPath, int64(len(dslSource)), strings.NewReader(dslSource))
}

// Add 写入一个条目；r 的长度必须等于 size。
func (w *Writer) Add(name string, size int64, r io.Reader) error {
	if err := w.tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: size, ModTime: w.at, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
		return fmt.Errorf("写入导出包条目 %s: %w", name, err)
	}
	n, err := io.Copy(w.tw, io.LimitReader(r, size+1))
	if err != nil {
		return fmt.Errorf("写入导出包条目 %s: %w", name, err)
	}
	if n != size {
		return fmt.Errorf("导出包条目 %s 的长度 %d 与声明的 %d 不一致", name, n, size)
	}
	return nil
}

// Close 结束 tar 并刷新 zstd。
func (w *Writer) Close() error {
	if err := w.tw.Close(); err != nil {
		return fmt.Errorf("结束导出包: %w", err)
	}
	if err := w.zw.Close(); err != nil {
		return fmt.Errorf("结束导出包: %w", err)
	}
	return nil
}

// Reader 读取 v2 导出包。先调用 ReadHead，再循环 Next 直到 io.EOF。
type Reader struct {
	zr      *zstd.Decoder
	tr      *tar.Reader
	m       *Manifest
	entries map[string]Entry
	next    int
}

// NewReader 打开 v2 导出包。
func NewReader(r io.Reader) (*Reader, error) {
	br := &peekReader{r: r}
	head := make([]byte, 4)
	n, _ := io.ReadFull(br, head)
	if !IsV2(head[:n]) {
		return nil, invalid("不是有效的 v2 导出包（应为 .zeokeel.tar.zst）")
	}
	br.buf = head[:n]
	zr, err := zstd.NewReader(br, zstd.WithDecoderConcurrency(1))
	if err != nil {
		return nil, invalid("不是有效的 v2 导出包: %v", err)
	}
	return &Reader{zr: zr, tr: tar.NewReader(zr)}, nil
}

// peekReader 把已读出的开头字节放回流中。
type peekReader struct {
	r   io.Reader
	buf []byte
}

func (p *peekReader) Read(b []byte) (int, error) {
	if len(p.buf) > 0 {
		n := copy(b, p.buf)
		p.buf = p.buf[n:]
		return n, nil
	}
	return p.r.Read(b)
}

// Close 释放解压器。
func (r *Reader) Close() { r.zr.Close() }

func (r *Reader) raw() (*tar.Header, error) {
	h, err := r.tr.Next()
	if errors.Is(err, io.EOF) {
		return nil, io.EOF
	}
	if err != nil {
		return nil, invalid("导出包已损坏: %v", err)
	}
	if h.Typeflag != tar.TypeReg {
		return nil, invalid("导出包条目 %q 不是普通文件", h.Name)
	}
	return h, nil
}

func (r *Reader) readFixed(name string, limit int64) ([]byte, error) {
	h, err := r.raw()
	if errors.Is(err, io.EOF) {
		return nil, invalid("导出包缺少 %s", name)
	}
	if err != nil {
		return nil, err
	}
	if h.Name != name {
		return nil, invalid("导出包的条目顺序错误：应为 %s，实际为 %s", name, h.Name)
	}
	if h.Size > limit {
		return nil, invalid("导出包的 %s 过大", name)
	}
	b, err := io.ReadAll(r.tr)
	if err != nil {
		return nil, invalid("导出包已损坏: %v", err)
	}
	return b, nil
}

// ReadHead 读取并校验 manifest.json 与 dsl.yaml（格式标识、条目名、DSL 可解析且恰有一个 Application）。
func (r *Reader) ReadHead() (*Manifest, string, error) {
	b, err := r.readFixed(EntryManifestPath, maxManifestBytes)
	if err != nil {
		return nil, "", err
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, "", invalid("导出包的 manifest.json 无效: %v", err)
	}
	if err := m.check(); err != nil {
		return nil, "", err
	}
	src, err := r.readFixed(EntryDSLPath, maxDSLBytes)
	if err != nil {
		return nil, "", err
	}
	if err := checkDSL(string(src)); err != nil {
		return nil, "", err
	}
	r.m = &m
	r.entries = make(map[string]Entry, len(m.Entries))
	for _, e := range m.Entries {
		r.entries[e.Path] = e
	}
	return &m, string(src), nil
}

// Next 返回下一个数据条目与其内容（在下一次调用 Next 前读取）。条目必须按 manifest 的顺序出现；
// 全部读完后返回 io.EOF，缺少条目时返回错误。
func (r *Reader) Next() (Entry, io.Reader, error) {
	if r.m == nil {
		return Entry{}, nil, errors.New("bundle: 先调用 ReadHead")
	}
	h, err := r.raw()
	if errors.Is(err, io.EOF) {
		if r.next < len(r.m.Entries) {
			return Entry{}, nil, invalid("导出包缺少条目 %s", r.m.Entries[r.next].Path)
		}
		return Entry{}, nil, io.EOF
	}
	if err != nil {
		return Entry{}, nil, err
	}
	if r.next >= len(r.m.Entries) || r.m.Entries[r.next].Path != h.Name {
		return Entry{}, nil, invalid("导出包条目 %s 不在 manifest 中或顺序错误", h.Name)
	}
	e := r.m.Entries[r.next]
	r.next++
	return e, r.tr, nil
}
