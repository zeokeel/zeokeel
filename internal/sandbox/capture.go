package sandbox

import (
	"fmt"
	"os"
	"sync"
)

// captureSnapshot 是一次输出采集的快照（head/tail 为副本）。
type captureSnapshot struct {
	Head     []byte
	Tail     []byte
	Total    int64
	FilePath string
	FileErr  string
}

// outputCapture 采集子进程某一路输出（stdout 或 stderr）：
//   - Head：前 8KB；Tail：后 8KB（20.3.12 的 stdout_head / stdout_tail / stderr_head / stderr_tail）；
//   - Total：总字节数（20.3.12 完整输出大小与流量统计口径）；
//   - 可选把完整输出流式写入宿主文件（OutputDir 模式），写失败时降级记录 FileErr 而不影响 head/tail 与计数。
//
// 并发安全：子进程输出由 os/exec 的复制 goroutine 写入，Wait 返回后读取快照。
type outputCapture struct {
	mu        sync.Mutex
	headLimit int
	tailLimit int
	head      []byte
	tail      []byte
	total     int64
	file      *os.File
	filePath  string
	fileErr   string
}

// newOutputCapture 创建采集器。path 非空时尝试以 0600 创建/截断该文件；打开失败不返回错误，
// 而是降级为仅 head/tail 并在快照的 FileErr 中记录原因（不影响命令执行与输出摘要）。
func newOutputCapture(headLimit, tailLimit int, path string) (*outputCapture, error) {
	if headLimit < 0 || tailLimit < 0 {
		return nil, fmt.Errorf("输出采集上限不能为负: head=%d tail=%d", headLimit, tailLimit)
	}
	c := &outputCapture{headLimit: headLimit, tailLimit: tailLimit}
	if path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			c.fileErr = fmt.Sprintf("打开完整输出文件 %q 失败: %v", path, err)
		} else {
			c.file = f
			c.filePath = path
		}
	}
	return c, nil
}

// Write 实现 io.Writer：始终返回 len(p), nil，避免磁盘错误中断子进程输出管道。
func (c *outputCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.total += int64(len(p))
	// head：只保留前 headLimit 字节
	if len(c.head) < c.headLimit {
		remain := c.headLimit - len(c.head)
		if len(p) <= remain {
			c.head = append(c.head, p...)
		} else {
			c.head = append(c.head, p[:remain]...)
		}
	}
	// tail：只保留最后 tailLimit 字节
	if c.tailLimit > 0 {
		if len(p) >= c.tailLimit {
			c.tail = append(c.tail[:0], p[len(p)-c.tailLimit:]...)
		} else {
			c.tail = append(c.tail, p...)
			if len(c.tail) > c.tailLimit {
				copy(c.tail, c.tail[len(c.tail)-c.tailLimit:])
				c.tail = c.tail[:c.tailLimit]
			}
		}
	}
	// 完整输出落盘（失败后降级并记录，后续不再尝试以免重复错误）
	if c.file != nil {
		if _, err := c.file.Write(p); err != nil {
			c.fileErr = fmt.Sprintf("写入完整输出文件 %q 失败: %v", c.filePath, err)
			_ = c.file.Close()
			c.file = nil
			c.filePath = ""
		}
	}
	return len(p), nil
}

// Close 关闭完整输出文件（幂等）。关闭错误记录到 FileErr。
func (c *outputCapture) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.file != nil {
		if err := c.file.Close(); err != nil && c.fileErr == "" {
			c.fileErr = fmt.Sprintf("关闭完整输出文件 %q 失败: %v", c.filePath, err)
		}
		c.file = nil
	}
	return nil
}

// snapshot 返回当前采集结果的独立副本。
func (c *outputCapture) snapshot() captureSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := captureSnapshot{
		Head:     append([]byte(nil), c.head...),
		Tail:     append([]byte(nil), c.tail...),
		Total:    c.total,
		FilePath: c.filePath,
		FileErr:  c.fileErr,
	}
	return s
}
