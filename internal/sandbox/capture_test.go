package sandbox

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func patternBytes(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('a' + i%26)
	}
	return b
}

func TestOutputCaptureConstants(t *testing.T) {
	t.Parallel()
	if OutputHeadBytes != 8192 || OutputTailBytes != 8192 {
		t.Fatalf("head/tail 应为 8KB（20.3.12），实际 %d/%d", OutputHeadBytes, OutputTailBytes)
	}
}

func TestOutputCaptureHeadTail(t *testing.T) {
	t.Parallel()
	c, err := newOutputCapture(OutputHeadBytes, OutputTailBytes, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	s := c.snapshot()
	if s.Total != 5 || string(s.Head) != "hello" || string(s.Tail) != "hello" {
		t.Fatalf("短输出快照异常: %+v", s)
	}
	if s.FilePath != "" {
		t.Fatalf("未配置文件时 FilePath 应为空: %q", s.FilePath)
	}

	c, err = newOutputCapture(OutputHeadBytes, OutputTailBytes, "")
	if err != nil {
		t.Fatal(err)
	}
	// 分多次写入 20000 字节：内容为 'a'+i%26
	data := patternBytes(20000)
	for i := 0; i < len(data); i += 777 {
		end := i + 777
		if end > len(data) {
			end = len(data)
		}
		if _, err := c.Write(data[i:end]); err != nil {
			t.Fatal(err)
		}
	}
	s = c.snapshot()
	if s.Total != int64(len(data)) {
		t.Fatalf("Total = %d，期望 %d", s.Total, len(data))
	}
	if !bytes.Equal(s.Head, data[:OutputHeadBytes]) {
		t.Fatalf("Head 不是前 %d 字节", OutputHeadBytes)
	}
	if !bytes.Equal(s.Tail, data[len(data)-OutputTailBytes:]) {
		t.Fatalf("Tail 不是后 %d 字节", OutputTailBytes)
	}
}

func TestOutputCaptureFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "stdout")
	c, err := newOutputCapture(OutputHeadBytes, OutputTailBytes, path)
	if err != nil {
		t.Fatal(err)
	}
	data := patternBytes(30000)
	if _, err := c.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	s := c.snapshot()
	if s.FilePath != path {
		t.Fatalf("FilePath = %q，期望 %q", s.FilePath, path)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("完整输出文件内容不符: got %d bytes, want %d", len(got), len(data))
	}
	if s.Total != int64(len(data)) {
		t.Fatalf("Total = %d", s.Total)
	}
}

func TestOutputCaptureFileErrorRecorded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// 用一个目录充当文件路径，写入必然失败；应记录错误但不 panic、不中断计数
	path := filepath.Join(dir, "as-dir")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	c, err := newOutputCapture(1024, 1024, path)
	if err != nil {
		t.Fatalf("文件打开失败时应降级为仅 head/tail: %v", err)
	}
	if c == nil {
		t.Fatal("采集器不应为 nil")
	}
	if _, err := c.Write([]byte("abc")); err != nil {
		t.Fatalf("Write 不应返回错误: %v", err)
	}
	s := c.snapshot()
	if s.Total != 3 || string(s.Head) != "abc" || string(s.Tail) != "abc" {
		t.Fatalf("降级采集异常: %+v", s)
	}
	if s.FileErr == "" {
		t.Fatalf("文件写入失败应记录 FileErr: %+v", s)
	}
	_ = c.Close()
}

func TestOutputCaptureLargeTailBoundary(t *testing.T) {
	t.Parallel()
	c, err := newOutputCapture(8, 8, "")
	if err != nil {
		t.Fatal(err)
	}
	// 恰好等于 head+tail 的长度：head 与 tail 不重叠
	data := []byte("0123456789abcdef")
	if _, err := c.Write(data); err != nil {
		t.Fatal(err)
	}
	s := c.snapshot()
	if string(s.Head) != "01234567" || string(s.Tail) != "89abcdef" {
		t.Fatalf("边界 head/tail 错误: head=%q tail=%q", s.Head, s.Tail)
	}
	// 多一字节：tail 滚动
	if _, err := c.Write([]byte("X")); err != nil {
		t.Fatal(err)
	}
	s = c.snapshot()
	if string(s.Head) != "01234567" || string(s.Tail) != "9abcdefX" {
		t.Fatalf("滚动后 head/tail 错误: head=%q tail=%q", s.Head, s.Tail)
	}
	if s.Total != 17 {
		t.Fatalf("Total = %d", s.Total)
	}
}
