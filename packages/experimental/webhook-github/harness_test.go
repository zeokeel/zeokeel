// Port helpers shared by the webhook-github spec ports: a log exporter that
// records the kernel's structured log records, standing in for the specs'
// `vi.spyOn(ctx.logger, 'warn')`.

package webhookgithub_test

import (
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

// logCapture records every log record the root logger exports.
type logCapture struct {
	mu      sync.Mutex
	records []cordis.LogRecord
}

// Export implements cordis.LogExporter.
func (c *logCapture) Export(record cordis.LogRecord) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, record)
}

// captureLogs attaches a recorder to root's logger service.
func captureLogs(t *testing.T, root cordis.Context) *logCapture {
	t.Helper()
	capture := &logCapture{}
	disposer := root.LoggerService().Exporter(capture)
	if disposer != nil {
		t.Cleanup(disposer.Dispose)
	}
	return capture
}

// count reports how many records carry level.
func (c *logCapture) count(level cordis.LogLevel) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	total := 0
	for _, record := range c.records {
		if record.Level == level {
			total++
		}
	}
	return total
}

// messages returns the messages of every record at level.
func (c *logCapture) messages(level cordis.LogLevel) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []string{}
	for _, record := range c.records {
		if record.Level == level {
			out = append(out, record.Message)
		}
	}
	return out
}
