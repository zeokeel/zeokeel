// Port of DSH packages/fs/tool-fs/src/index.ts.
//
// Model-facing read, read_image, write, edit, and apply_patch tools over
// `ctx.fs`. This package owns schemas, validation, read windows, formatting,
// and observation events, never a concrete provider. An optional event
// policy supplies mutation guards; without one the tools use unconditional
// provider calls.

package toolfs

import (
	"errors"
	"fmt"
	"math"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name used by loader diagnostics.
const Name = "tool-fs"

// Config is the plugin config (DSH `Config`); json tags are the DSH keys.
type Config struct {
	// Read registers `read` and its guidance.
	Read bool `json:"read"`
	// ReadImage registers `read_image` while an attachment store is mounted.
	ReadImage bool `json:"readImage"`
	// Write registers `write` and its guidance.
	Write bool `json:"write"`
	// Edit registers `edit` and its guidance.
	Edit bool `json:"edit"`
	// ApplyPatch registers `apply_patch`; nil follows the resolved Edit.
	ApplyPatch *bool `json:"applyPatch"`
	// ReadLimit is the default and maximum number of lines of one `read`.
	ReadLimit float64 `json:"readLimit"`
	// ReadMaxLineLength is the maximum characters returned for one line.
	ReadMaxLineLength float64 `json:"readMaxLineLength"`
	// ReadMaxBytes is the maximum bytes returned for the selected lines.
	ReadMaxBytes float64 `json:"readMaxBytes"`
	// ReadStreamMinSize is the size at which files stream.
	ReadStreamMinSize float64 `json:"readStreamMinSize"`
}

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("read", schemastery.Boolean().Default(true)),
	schemastery.Field("readImage", schemastery.Boolean().Default(true)),
	schemastery.Field("write", schemastery.Boolean().Default(true)),
	schemastery.Field("edit", schemastery.Boolean().Default(true)),
	schemastery.Field("applyPatch", schemastery.Boolean()),
	schemastery.Field("readLimit", schemastery.Number().Default(READ_LIMIT)),
	schemastery.Field("readMaxLineLength", schemastery.Number().Default(READ_MAX_LINE_LENGTH)),
	schemastery.Field("readMaxBytes", schemastery.Number().Default(READ_MAX_BYTES)),
	schemastery.Field("readStreamMinSize", schemastery.Number().Default(STREAM_MIN_SIZE)),
)

// assertPositiveInteger guards every read cap: a positive integer, or
// windowing arithmetic misbehaves silently.
func assertPositiveInteger(name string, value float64) (int, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) || value < 1 || value > math.MaxInt32*1024.0 {
		return 0, fmt.Errorf("tool-fs: %s must be a positive integer", name)
	}
	return int(value), nil
}

// Plugin is the `tool-fs` Loader row (inject tools, fs, systemPrompt,
// workingDirectory).
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `inject = ['tools', 'fs', 'systemPrompt', 'workingDirectory']`.
func (*Plugin) Inject() []string {
	return []string{tools.ServiceName, dshfs.ServiceName, systemprompt.ServiceName, workingdirectory.ServiceName}
}

// ConfigSchema implements cordis config validation.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// plugin is one registration scope of the suite.
type plugin struct {
	ctx cordis.Context
}

// fs is the live `ctx.fs`.
func (p *plugin) fs() (dshfs.FileSystem, error) {
	fs, ok := cordis.Get(p.ctx, dshfs.Key)
	if !ok || fs == nil {
		return nil, errors.New("tool-fs: ctx.fs is not available")
	}
	return fs, nil
}

// register registers a definition for the scope's lifetime.
func (p *plugin) register(definition *tools.ToolDefinition) error {
	service, err := p.ctx.Require(tools.Key)
	if err != nil {
		return err
	}
	_, err = service.Register(p.ctx, definition)
	return err
}

// Activate registers the selected filesystem tools; `read_image`
// additionally requires a mounted attachment store.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	if value == nil {
		value = map[string]any{}
	}
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	applyPatch := config.Edit
	if config.ApplyPatch != nil {
		applyPatch = *config.ApplyPatch
	}
	limit, err := assertPositiveInteger("readLimit", config.ReadLimit)
	if err != nil {
		return err
	}
	maxLineLength, err := assertPositiveInteger("readMaxLineLength", config.ReadMaxLineLength)
	if err != nil {
		return err
	}
	maxBytes, err := assertPositiveInteger("readMaxBytes", config.ReadMaxBytes)
	if err != nil {
		return err
	}
	streamMinSize, err := assertPositiveInteger("readStreamMinSize", config.ReadStreamMinSize)
	if err != nil {
		return err
	}
	p := &plugin{ctx: ctx}
	if config.Read {
		if err := p.applyReadTool(ReadToolCaps{Limit: limit, MaxLineLength: maxLineLength, MaxBytes: maxBytes, StreamMinSize: streamMinSize}); err != nil {
			return err
		}
	}
	// read_image is composition-conditional: without a mounted attachment
	// store the tool never registers.
	if config.ReadImage {
		if _, err := ctx.Inject([]string{attachment.ServiceName}, func(imageCtx cordis.Context) error {
			return (&plugin{ctx: imageCtx}).applyReadImageTool()
		}); err != nil {
			return err
		}
	}
	if config.Write || config.Edit || applyPatch {
		fs, err := p.fs()
		if err != nil {
			return err
		}
		sandbox, err := NewFsSandboxController(ctx, fs)
		if err != nil {
			return err
		}
		if config.Write {
			if err := p.applyWriteTool(sandbox, config.Edit); err != nil {
				return err
			}
		}
		if config.Edit {
			if err := p.applyEditTool(sandbox); err != nil {
				return err
			}
		}
		if applyPatch {
			if err := p.applyApplyPatchTool(sandbox); err != nil {
				return err
			}
		}
	}
	return nil
}
