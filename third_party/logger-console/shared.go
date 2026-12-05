// Port of DSH vendor/logger-console/src/shared.ts.
//
// Shared console log exporter implementation, plus the slice of Cordis
// `Logger.color` / `Logger.code` (vendor/cordis/src/logger.ts) it renders with.

package loggerconsole

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the plugin name (DSH `ConsoleExporter.name`).
const Name = "logger-console"

// Config is DSH `ConsoleExporter.Config`.
var Config = schemastery.Object(
	schemastery.Field("colors", schemastery.Union(schemastery.Const(false), schemastery.Number())),
	schemastery.Field("maxLength", schemastery.Number()),
	schemastery.Field("levels", schemastery.Dict(schemastery.Number())),
	schemastery.Field("showDiff", schemastery.Boolean().Default(false)),
	schemastery.Field("showTime", schemastery.String().Default("yyyy-MM-dd hh:mm:ss ")),
	schemastery.Field("label", schemastery.Object(
		schemastery.Field("width", schemastery.Number()),
		schemastery.Field("margin", schemastery.Number()),
		schemastery.Field("align", schemastery.Union("left", "right")),
	)),
)

// LabelStyle formats the logger name label.
type LabelStyle struct {
	Width  *int   `json:"width,omitempty"`
	Margin *int   `json:"margin,omitempty"`
	Align  string `json:"align,omitempty"`
}

// Options is the decoded Config. Colors is the color support level (0 or
// `false` disables colors); nil selects the default.
type Options struct {
	Colors    any                `json:"colors,omitempty"`
	MaxLength *float64           `json:"maxLength,omitempty"`
	Levels    map[string]float64 `json:"levels,omitempty"`
	ShowDiff  bool               `json:"showDiff"`
	ShowTime  string             `json:"showTime"`
	Label     *LabelStyle        `json:"label,omitempty"`
}

// c16 / c256 are Cordis' logger name palettes.
var (
	c16  = []int{6, 2, 3, 4, 5, 1}
	c256 = []int{
		20, 21, 26, 27, 32, 33, 38, 39, 40, 41, 42, 43, 44, 45, 56, 57, 62,
		63, 68, 69, 74, 75, 76, 77, 78, 79, 80, 81, 92, 93, 98, 99, 112, 113,
		129, 134, 135, 148, 149, 160, 161, 162, 163, 164, 165, 166, 167, 168,
		169, 170, 171, 172, 173, 178, 179, 184, 185, 196, 197, 198, 199, 200,
		201, 202, 203, 204, 205, 206, 207, 208, 209, 214, 215, 220, 221,
	}
)

// Color is Cordis `Logger.color`.
func Color(colors int, code int, value string, decoration string) string {
	if colors == 0 {
		return value
	}
	if colors < 2 {
		decoration = ""
	}
	if code < 8 {
		return fmt.Sprintf("\u001b[3%d%sm%s\u001b[0m", code, decoration, value)
	}
	return fmt.Sprintf("\u001b[38;5;%d%sm%s\u001b[0m", code, decoration, value)
}

// Code is Cordis `Logger.code`: a stable palette color for a logger name
// (UTF-16 code units, 32-bit wrapping hash). With colors disabled it returns
// -1 (DSH `undefined`).
func Code(name string, level int) int {
	var hash int32
	for _, unit := range utf16Units(name) {
		hash = (hash << 3) - hash + int32(unit) + 13
	}
	var palette []int
	switch {
	case level <= 0:
		return -1
	case level >= 2:
		palette = c256
	default:
		palette = c16
	}
	abs := int64(hash)
	if abs < 0 {
		abs = -abs
	}
	return palette[abs%int64(len(palette))]
}

func utf16Units(s string) []uint16 {
	out := make([]uint16, 0, len(s))
	for _, r := range s {
		if r >= 0x10000 {
			r -= 0x10000
			out = append(out, uint16(0xD800+(r>>10)), uint16(0xDC00+(r&0x3FF)))
			continue
		}
		out = append(out, uint16(r))
	}
	return out
}

// ConsoleExporter renders log records to a writer (stdout by default).
type ConsoleExporter struct {
	Colors   int
	ShowDiff bool
	ShowTime string
	Label    *LabelStyle
	// Out is the destination (DSH `console.log`).
	Out io.Writer
	// Now is the clock for the time prefix (tests).
	Now func() time.Time

	mu        sync.Mutex
	timestamp int64
}

// NewConsoleExporter applies DSH's defaults then options.
func NewConsoleExporter(options Options) *ConsoleExporter {
	e := &ConsoleExporter{Colors: DefaultColors(), ShowTime: "yyyy-MM-dd hh:mm:ss ", Out: os.Stdout, Now: time.Now, timestamp: time.Now().UnixMilli()}
	switch v := options.Colors.(type) {
	case bool:
		e.Colors = 0
	case float64:
		e.Colors = int(v)
	case int:
		e.Colors = v
	}
	e.ShowDiff = options.ShowDiff
	e.ShowTime = options.ShowTime
	e.Label = options.Label
	return e
}

func prefixOf(level cordis.LogLevel) string {
	name := level.String()
	if name == "" {
		return "[?]"
	}
	return "[" + strings.ToUpper(name[:1]) + "]"
}

// Render is DSH `render(message)`.
func (e *ConsoleExporter) Render(record cordis.LogRecord) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	prefix := prefixOf(record.Level)
	margin := 1
	if e.Label != nil && e.Label.Margin != nil {
		margin = *e.Label.Margin
	}
	space := strings.Repeat(" ", max(margin, 0))
	indent, output := 3+len(space), ""
	if e.ShowTime != "" {
		indent += len(e.ShowTime)
		output += Color(e.Colors, 8, cosmokit.Template(e.ShowTime, e.Now()), "")
	}
	code := Code(record.Name, e.Colors)
	label := Color(e.Colors, code, record.Name, ";1")
	width := 0
	if e.Label != nil && e.Label.Width != nil {
		width = *e.Label.Width
	}
	padLength := width + len(label) - len(record.Name)
	if e.Label != nil && e.Label.Align == "right" {
		output += pad(label, padLength, true) + space + prefix + space
		indent += width + len(space)
	} else {
		output += prefix + space + pad(label, padLength, false) + space
	}
	output += strings.ReplaceAll(record.Message, "\n", "\n"+strings.Repeat(" ", indent))
	if e.ShowDiff && e.timestamp != 0 {
		output += Color(e.Colors, code, " +"+cosmokit.FormatTime(float64(record.TsUnixMs-e.timestamp)), "")
	}
	e.timestamp = record.TsUnixMs
	return output
}

func pad(value string, length int, start bool) string {
	if len(value) >= length {
		return value
	}
	fill := strings.Repeat(" ", length-len(value))
	if start {
		return fill + value
	}
	return value + fill
}

// Export implements cordis.LogExporter (DSH `console.log(render(message))`).
func (e *ConsoleExporter) Export(record cordis.LogRecord) {
	line := e.Render(record)
	fmt.Fprintln(e.Out, line)
}
