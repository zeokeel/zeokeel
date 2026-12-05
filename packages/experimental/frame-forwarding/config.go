// Port of DSH packages/experimental/frame-forwarding/src/config.ts.
//
// Native receiver limits for the Desktop window.

package frameforwarding

import (
	"fmt"

	z "github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ConfigSchema is DSH's validated receiver limits schema.
var ConfigSchema = z.Object(
	z.Field("maxFrames", z.Natural().Min(3).Max(16).Default(3)),
	z.Field("maxBytes", z.Union(z.Const("auto"), z.Natural().Min(4096)).Default("auto")),
	z.Field("requestTimeoutMs", z.Natural().Min(1).Max(2_147_483_646).Default(10_000)),
	z.Field("maxPendingRequests", z.Natural().Min(1).Max(65536).Default(128)),
	z.Field("maxQueuedEvents", z.Natural().Min(1).Max(4096).Default(256)),
)

// MaxBytes is the configured window budget: `auto` or a byte count.
type MaxBytes struct {
	// Auto is DSH `'auto'`: half of physical memory and at least 256 MiB.
	Auto bool
	// Bytes is the configured byte count when Auto is false.
	Bytes int64
}

// Config is the receiver limits passed to the Host service.
type Config struct {
	// MaxFrames is the maximum surfaces per channel. Video needs one displayed
	// surface, one in flight and one for the producer to render into.
	MaxFrames int
	// MaxBytes is the native surface allocation budget that every channel of
	// the Desktop window shares, including idle pooled surfaces. The budget
	// never exceeds physical memory; a larger byte count is reduced to it with
	// a Host warning when the first channel opens.
	MaxBytes MaxBytes
	// RequestTimeoutMs is the deadline for adapter detection, native frame
	// delivery including each Desktop shared-texture exchange, producer
	// handshakes, and producer acknowledgements, in milliseconds.
	RequestTimeoutMs int64
	// MaxPendingRequests is the maximum control requests per producer
	// connection awaiting acknowledgement.
	MaxPendingRequests int
	// MaxQueuedEvents is the channel events retained for a renderer that has
	// not read them yet.
	MaxQueuedEvents int
}

// ResolveConfig validates a raw config against ConfigSchema and decodes it
// (DSH `FrameForwarding.Config(value)`).
func ResolveConfig(value any) (Config, error) {
	resolved, err := ConfigSchema.Validate(value)
	if err != nil {
		return Config{}, err
	}
	fields, _ := resolved.(map[string]any)
	config := Config{
		MaxFrames:          int(number(fields["maxFrames"])),
		RequestTimeoutMs:   int64(number(fields["requestTimeoutMs"])),
		MaxPendingRequests: int(number(fields["maxPendingRequests"])),
		MaxQueuedEvents:    int(number(fields["maxQueuedEvents"])),
	}
	switch bytes := fields["maxBytes"].(type) {
	case string:
		config.MaxBytes = MaxBytes{Auto: true}
	default:
		config.MaxBytes = MaxBytes{Bytes: int64(number(bytes))}
	}
	return config, nil
}

func number(value any) float64 {
	switch n := value.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	}
	return 0
}

// String renders the setting as DSH's template literal does.
func (m MaxBytes) String() string {
	if m.Auto {
		return "auto"
	}
	return fmt.Sprint(m.Bytes)
}

// WindowBudget resolves the window allocation budget for this machine: `auto`
// is half of physical memory and at least 256 MiB, and no budget exceeds
// physical memory.
func WindowBudget(maxBytes MaxBytes, physicalMemory int64) int64 {
	requested := maxBytes.Bytes
	if maxBytes.Auto {
		requested = max(256*1024*1024, physicalMemory/2)
	}
	return min(requested, physicalMemory)
}
