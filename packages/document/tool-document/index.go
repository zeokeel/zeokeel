// Port of DSH packages/document/tool-document/src/index.ts.
//
// Model-facing Office tools render document pages, convert documents, and
// recalculate workbooks through the shared `officeKit` service. Tools are
// added for an Agent after an Office skill loads; a missing service makes
// their calls fail as `unavailable`. Reads use the filesystem backend's read
// authority; each call reads one source byte before the service runs, so a
// cached result never answers a call that cannot read the source. Converted
// files stay in the Office kit's private output store.

package tooldocument

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	officekit "github.com/zeokeel/zeokeel/packages/document/office-kit"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
	"github.com/zeokeel/zeokeel/packages/subagent/subagent"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Name is the Cordis plugin name used by Loader diagnostics.
const Name = "tool-document"

// Config is the plugin config (DSH `Config`): activation skills and render
// bounds; lower deployment attachment limits take precedence.
type Config struct {
	// ActivationSkills are the skill names whose successful loading admits all
	// three tools from the following step.
	ActivationSkills []string `json:"activationSkills"`
	// MaxImages is the maximum images one render returns.
	MaxImages int `json:"maxImages"`
	// MaxImagePixels is the maximum pixels of each image.
	MaxImagePixels int64 `json:"maxImagePixels"`
	// MaxImageDimension is the maximum width and height of each image.
	MaxImageDimension int `json:"maxImageDimension"`
	// MaxImageBytes is the maximum PNG bytes across all images of one render.
	MaxImageBytes int64 `json:"maxImageBytes"`
}

// Config defaults.
const (
	DefaultMaxImages         = 20
	DefaultMaxImagePixels    = 8_388_608
	DefaultMaxImageDimension = 8192
	DefaultMaxImageBytes     = 32 * 1024 * 1024
	// maxSafeInteger is DSH's `Number.MAX_SAFE_INTEGER`.
	maxSafeInteger = 1<<53 - 1
)

// ConfigSchema is DSH `Config`.
var ConfigSchema = schemastery.Object(
	schemastery.Field("activationSkills", schemastery.Array(schemastery.String().Pattern(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)).
		Min(1).Default([]any{"office"})),
	schemastery.Field("maxImages", schemastery.Natural().Min(1).Max(10_000).Default(DefaultMaxImages)),
	schemastery.Field("maxImagePixels", schemastery.Natural().Min(1).Max(16_777_216).Default(DefaultMaxImagePixels)),
	schemastery.Field("maxImageDimension", schemastery.Natural().Min(1).Max(16_777_216).Default(DefaultMaxImageDimension)),
	schemastery.Field("maxImageBytes", schemastery.Natural().Min(1).Max(maxSafeInteger).Default(DefaultMaxImageBytes)),
)

// imageMediaTypes are the stored encodings of a rendered PNG: attachment
// normalization keeps it or re-encodes it as JPEG or WebP.
var imageMediaTypes = []any{"image/png", "image/jpeg", "image/webp"}

// documentToolNames are the three tools this plugin registers, in DSH's order.
var documentToolNames = []string{ToolRender, ToolConvert, ToolRecalculate}

// declaredToolNames also carry the earlier `office_*` names, so Sessions
// recorded before the rename restore the tools too.
var declaredToolNames = append(append([]string{}, documentToolNames...),
	"office_render", "office_convert", "office_recalculate")

// Plugin is the Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `inject = ['tools', 'fs', 'workingDirectory', 'agents']`;
// `officeKit` is read at each call.
func (*Plugin) Inject() []string {
	return []string{tools.ServiceName, dshfs.ServiceName, workingdirectory.ServiceName, agent.ServiceName}
}

// ConfigSchema implements cordis config validation.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate registers the Office tools and adds them for each Agent after a
// successful skill load or an earlier Office declaration.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	if value == nil {
		value = map[string]any{}
	}
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	if config.MaxImages == 0 {
		config.MaxImages = DefaultMaxImages
	}
	if config.MaxImagePixels == 0 {
		config.MaxImagePixels = DefaultMaxImagePixels
	}
	if config.MaxImageDimension == 0 {
		config.MaxImageDimension = DefaultMaxImageDimension
	}
	if config.MaxImageBytes == 0 {
		config.MaxImageBytes = DefaultMaxImageBytes
	}
	if len(config.ActivationSkills) == 0 {
		config.ActivationSkills = []string{"office"}
	}
	return apply(ctx, config)
}

// apply wires the tool suite into one registration scope.
func apply(ctx cordis.Context, config Config) error {
	skills := map[string]bool{}
	for _, name := range config.ActivationSkills {
		skills[name] = true
	}
	registry := tools.NewAgentToolRegistry()
	service, err := ctx.Require(tools.Key)
	if err != nil {
		return err
	}
	p := &plugin{ctx: ctx, config: config}
	// Tools are added for one Agent at a time; the definitions are registered
	// once for the whole scope.
	add := func(target agent.Agent) error { return registry.Set(target, documentToolNames) }
	// `tools.OnResult` unwraps the pipeline's scope carrier (the `tools/result`
	// emit carries one), so this listener sees live results from the real loop,
	// not only hand-emitted ones.
	if _, err := tools.OnResult(ctx, func(exec *tools.ToolExecution, result tools.ToolExecutionResult) error {
		if exec == nil || exec.Agent == nil || exec.Name != "skill" {
			return nil
		}
		if result.IsError {
			return nil
		}
		if name, ok := toolArgumentString(exec.Arguments, "name"); ok && skills[name] {
			p.addTools(add, exec.Agent)
		}
		return nil
	}); err != nil {
		return err
	}
	// Same for `session/event`, whose emit also carries a scope carrier.
	if _, err := session.OnEvent(ctx, func(sess *session.Session, event session.SessionEvent) {
		if sess == nil || event.Type != "user/message" {
			return
		}
		data := jsonObject(event.Data)
		source := jsonObject(data["source"])
		if kind, _ := source["kind"].(string); kind != "skill-invocation" {
			return
		}
		name, _ := source["name"].(string)
		if !skills[name] {
			return
		}
		agents, ok := ctx.Get(agent.Key)
		if !ok || agents == nil {
			return
		}
		live, found := agents.Get(sess.ID())
		if found && live != nil && live.Session() == sess {
			p.addTools(add, live)
		}
	}); err != nil {
		return err
	}
	// Native request headers retain these declarations across resume and fork.
	restore := func(target agent.Agent) error {
		header := target.Session().RequestHeader()
		if header == nil {
			return nil
		}
		for _, schema := range header.Tools {
			for _, name := range declaredToolNames {
				if schema.Name == name {
					return add(target)
				}
			}
		}
		return nil
	}
	// `agent.OnCreated` unwraps the registry's scope carrier (the `agent/created`
	// emit carries one), so a resumed Agent really restores its declaration; a
	// plain listener would only see hand-emitted payloads.
	if _, err := agent.OnCreated(ctx, func(_ context.Context, payload agent.CreatedPayload) error {
		if payload.Agent == nil {
			return nil
		}
		if err := restore(payload.Agent); err != nil {
			p.ctx.Logger().Warn("tool-document: cannot restore the Office tools for "+string(payload.Agent.ID())+": "+err.Error(), nil)
		}
		return nil
	}); err != nil {
		return err
	}
	disposers := make([]func(), 0, len(documentToolNames))
	for _, definition := range p.definitions() {
		dispose, err := registry.Register(definition)
		if err != nil {
			return err
		}
		disposers = append(disposers, dispose)
	}
	// The definitions live as long as this fiber.
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{cordis.CleanupOf(func() {
			for _, dispose := range disposers {
				dispose()
			}
		})}
	}); err != nil {
		return err
	}
	// Including after registration lets a name conflict fail this plugin at
	// load.
	if _, err := service.Include(ctx, registry); err != nil {
		return err
	}
	// Agents created before this plugin loaded receive no creation event.
	if agents, ok := ctx.Get(agent.Key); ok && agents != nil {
		for _, existing := range agents.List() {
			if err := restore(existing); err != nil {
				p.ctx.Logger().Warn("tool-document: cannot restore the Office tools for "+string(existing.ID())+": "+err.Error(), nil)
			}
		}
	}
	return nil
}

// addTools admits the Office tools for one Agent, reporting a refused addition
// instead of failing the triggering event.
func (p *plugin) addTools(add func(agent.Agent) error, target agent.Agent) {
	if err := add(target); err != nil {
		p.ctx.Logger().Warn("tool-document: cannot add the Office tools for "+string(target.ID())+": "+err.Error(), nil)
	}
}

// toolArgumentString reads one string member of a tool's raw arguments.
func toolArgumentString(raw json.RawMessage, key string) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return "", false
	}
	value, ok := fields[key].(string)
	return value, ok
}

// jsonObject reads one JSON-shaped value as a map, through its JSON form so
// structs and maps answer alike.
func jsonObject(value any) map[string]any {
	if value == nil {
		return nil
	}
	if fields, ok := value.(map[string]any); ok {
		return fields
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var fields map[string]any
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return nil
	}
	return fields
}

// plugin is one registration scope of the suite.
type plugin struct {
	ctx    cordis.Context
	config Config
}

// office returns the live `ctx.officeKit`, or nil when it is not mounted.
func (p *plugin) office() *officekit.OfficeKit {
	kit, ok := p.ctx.Get(officekit.Key)
	if !ok {
		return nil
	}
	return kit
}

// fs returns the live `ctx.fs`.
func (p *plugin) fs() dshfs.FileSystem {
	value, _ := p.ctx.Get(dshfs.Key)
	return value
}

// definitions builds the three tool definitions.
func (p *plugin) definitions() []*tools.ToolDefinition {
	render, err := tools.DefineTool(tools.DefineToolOptions[RenderArgs, OfficeRenderValue]{
		Name:        ToolRender,
		Description: "Render document pages, slides, or worksheet areas as images you can view.",
		Parameters:  renderParameters(),
		Output: tools.DefineToolOutput[RenderArgs, OfficeRenderValue]{
			Schema:           renderOutputSchema(),
			Render:           func(_ RenderArgs, value OfficeRenderValue) []llm.ContentBlock { return RenderImagesContent(value) },
			PresentationMeta: func(_ RenderArgs, value OfficeRenderValue) any { return presentationPath{Path: value.Path} },
		},
		IsConcurrencySafe: func(RenderArgs) bool { return true },
		Execute:           p.executeRender,
		PresentCall:       presentRenderCall,
	})
	if err != nil {
		panic(err)
	}
	convert, err := tools.DefineTool(tools.DefineToolOptions[ConvertArgs, OfficeFileValue]{
		Name:        ToolConvert,
		Description: "Convert a document to another format. Return a temporary file to copy to its destination with the shell.",
		Parameters:  convertParameters(),
		Output:      fileOutput[ConvertArgs](OperationConvert, OutputFormats),
		IsConcurrencySafe: func(ConvertArgs) bool {
			return false
		},
		Execute:     p.executeConvert,
		PresentCall: presentConvertCall,
	})
	if err != nil {
		panic(err)
	}
	recalculate, err := tools.DefineTool(tools.DefineToolOptions[RecalculateArgs, OfficeFileValue]{
		Name:        ToolRecalculate,
		Description: "Recalculate spreadsheet formulas. Return a temporary workbook to copy to its destination with the shell.",
		Parameters:  recalculateParameters(),
		Output:      fileOutput[RecalculateArgs](OperationRecalculate, RecalculationFormats),
		IsConcurrencySafe: func(RecalculateArgs) bool {
			return false
		},
		Execute:     p.executeRecalculate,
		PresentCall: presentRecalculateCall,
	})
	if err != nil {
		panic(err)
	}
	return []*tools.ToolDefinition{render, convert, recalculate}
}

// presentationPath is the render result's presentation metadata.
type presentationPath struct {
	Path string `json:"path"`
}

// filePresentation is the file result's presentation metadata.
type filePresentation struct {
	Path string `json:"path"`
	File string `json:"file"`
}

// renderParameters are DSH's `RENDER_PARAMETERS`.
func renderParameters() tools.ParameterSchemaSpec {
	return tools.ParameterSchemaSpec{
		tools.Prop("input", tools.ValueSchemaSpec{Type: "string", Required: true,
			Description: "Path to doc, docx, odt, xls, xlsx, ods, ppt, pptx, odp, or pdf; not modified."}),
		tools.Prop("pages", tools.ValueSchemaSpec{Type: "array", Items: &tools.ValueSchemaSpec{Type: "integer"},
			Description: "Distinct one-based pages or slides; omit for all. Spreadsheets use sheet and range instead."}),
		tools.Prop("sheet", tools.ValueSchemaSpec{Type: "string",
			Description: "Exact worksheet name; omit to render every visible sheet."}),
		tools.Prop("range", tools.ValueSchemaSpec{Type: "string",
			Description: "A1 range, such as A1:H40; requires sheet. Omit for the used area."}),
		tools.Prop("dpi", tools.ValueSchemaSpec{Type: "integer",
			Description: "Resolution from 24 to 600; default 144."}),
		tools.Prop("renderer", tools.ValueSchemaSpec{Type: "string", Enum: Renderers,
			Description: "Rendering backend; omit to use the first available for this file type. poppler renders pdf only."}),
	}
}

// convertParameters are DSH's `CONVERT_PARAMETERS`.
func convertParameters() tools.ParameterSchemaSpec {
	return tools.ParameterSchemaSpec{
		tools.Prop("input", tools.ValueSchemaSpec{Type: "string", Required: true,
			Description: "Path to doc, docx, odt, xls, xlsx, ods, ppt, pptx, or odp; not modified."}),
		tools.Prop("format", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: OutputFormats,
			Description: "Word: pdf, docx, odt, txt. Excel: pdf, xlsx, ods, csv. PowerPoint: pdf, pptx, odp."}),
		tools.Prop("sheet", tools.ValueSchemaSpec{Type: "string",
			Description: "Exact worksheet name for CSV only; required when the workbook has several sheets."}),
	}
}

// recalculateParameters are DSH's `RECALCULATE_PARAMETERS`.
func recalculateParameters() tools.ParameterSchemaSpec {
	return tools.ParameterSchemaSpec{
		tools.Prop("input", tools.ValueSchemaSpec{Type: "string", Required: true,
			Description: "Path to an xls, xlsx, or ods workbook; not modified."}),
		tools.Prop("format", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: RecalculationFormats,
			Description: "Output workbook format."}),
	}
}

// imageSchema is DSH's `IMAGE_SCHEMA`: one rendered image in a render result.
func imageSchema() tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Closed, Properties: tools.ParameterSchemaSpec{
		tools.Prop("page", tools.ValueSchemaSpec{Type: "integer"}),
		tools.Prop("sheet", tools.ValueSchemaSpec{Type: "string"}),
		tools.Prop("range", tools.ValueSchemaSpec{Type: "string"}),
		tools.Prop("attachmentId", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("mediaType", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: imageMediaTypes}),
		tools.Prop("bytes", tools.ValueSchemaSpec{Type: "integer", Required: true}),
		tools.Prop("width", tools.ValueSchemaSpec{Type: "integer", Required: true}),
		tools.Prop("height", tools.ValueSchemaSpec{Type: "integer", Required: true}),
		tools.Prop("originalDimensions", tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Closed,
			Properties: tools.ParameterSchemaSpec{
				tools.Prop("width", tools.ValueSchemaSpec{Type: "integer", Required: true}),
				tools.Prop("height", tools.ValueSchemaSpec{Type: "integer", Required: true}),
			}}),
	}}
}

// missingFontsSchema is DSH's `MISSING_FONTS_SCHEMA`.
func missingFontsSchema() tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{Type: "array", Required: true, Items: &tools.ValueSchemaSpec{Type: "string"}}
}

// renderOutputSchema is DSH's `document_render` output.
func renderOutputSchema() tools.ValueSchemaSpec {
	return tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Closed, Properties: tools.ParameterSchemaSpec{
		tools.Prop("operation", tools.ValueSchemaSpec{Type: "string", Const: "render", HasConst: true, Required: true}),
		tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true,
			Description: "Canonical absolute input path."}),
		tools.Prop("pageCount", tools.ValueSchemaSpec{Type: "integer", Required: true,
			Description: "Pages or slides of a document, or visible worksheets."}),
		tools.Prop("dpi", tools.ValueSchemaSpec{Type: "integer", Required: true}),
		tools.Prop("images", tools.ValueSchemaSpec{Type: "array", Required: true, Items: ptrSchema(imageSchema())}),
		tools.Prop("missingFonts", missingFontsSchema()),
		tools.Prop("renderer", tools.ValueSchemaSpec{Type: "string", Enum: Renderers, Required: true}),
	}}
}

// ptrSchema returns a pointer to a schema copy.
func ptrSchema(schema tools.ValueSchemaSpec) *tools.ValueSchemaSpec { return &schema }

// fileOutput is the output definition of a file-producing operation whose
// `format` is one of `formats`.
func fileOutput[A any](operation string, formats []any) tools.DefineToolOutput[A, OfficeFileValue] {
	return tools.DefineToolOutput[A, OfficeFileValue]{
		Schema: tools.ValueSchemaSpec{Type: "object", AdditionalProperties: tools.Closed, Properties: tools.ParameterSchemaSpec{
			tools.Prop("operation", tools.ValueSchemaSpec{Type: "string", Const: operation, HasConst: true, Required: true}),
			tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true,
				Description: "Canonical absolute input path."}),
			tools.Prop("file", tools.ValueSchemaSpec{Type: "string", Required: true,
				Description: "Absolute path of the temporary output file."}),
			tools.Prop("format", tools.ValueSchemaSpec{Type: "string", Required: true, Enum: formats}),
			tools.Prop("bytes", tools.ValueSchemaSpec{Type: "integer", Required: true}),
			tools.Prop("pageCount", tools.ValueSchemaSpec{Type: "integer",
				Description: "Page count the converter reports for the output."}),
			tools.Prop("missingFonts", missingFontsSchema()),
		}},
		Render: func(_ A, value OfficeFileValue) []llm.ContentBlock { return RenderFileContent(value) },
		PresentationMeta: func(_ A, value OfficeFileValue) any {
			return filePresentation{Path: value.Path, File: value.File}
		},
	}
}

// presentRenderCall presents a pending render.
func presentRenderCall(args RenderArgs) tools.ToolCallView {
	return tools.GenericCallView{Title: "Render " + args.Input, Kind: tools.KindRead,
		Locations: []tools.FileLocation{{Path: args.Input}}}
}

// presentConvertCall presents a pending conversion.
func presentConvertCall(args ConvertArgs) tools.ToolCallView {
	return tools.GenericCallView{Title: "Convert " + args.Input + " to " + args.Format, Kind: tools.KindOther,
		Locations: []tools.FileLocation{{Path: args.Input}}}
}

// presentRecalculateCall presents a pending recalculation.
func presentRecalculateCall(args RecalculateArgs) tools.ToolCallView {
	return tools.GenericCallView{Title: "Recalculate " + args.Input, Kind: tools.KindOther,
		Locations: []tools.FileLocation{{Path: args.Input}}}
}

// preparedInput is the resolved call input.
type preparedInput struct {
	agent  agent.Agent
	kit    *officekit.OfficeKit
	target dshfs.FsTarget
	source officekit.OfficeKitSource
}

// executeRender runs `document_render`.
func (p *plugin) executeRender(args RenderArgs, exec *tools.ToolExecution) (OfficeRenderValue, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return OfficeRenderValue{}, err
	}
	if err := CheckParameterNames(ToolRender, raw); err != nil {
		return OfficeRenderValue{}, err
	}
	family, err := InputFamily(OperationRender, args.Input)
	if err != nil {
		return OfficeRenderValue{}, err
	}
	if err := CheckRenderArguments(args, family); err != nil {
		return OfficeRenderValue{}, err
	}
	prepared, err := p.prepareInput(OperationRender, args.Input, exec)
	if err != nil {
		return OfficeRenderValue{}, err
	}
	return p.render(exec.Signal, args, prepared)
}

// executeConvert runs `document_convert`.
func (p *plugin) executeConvert(args ConvertArgs, exec *tools.ToolExecution) (OfficeFileValue, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return OfficeFileValue{}, err
	}
	if err := CheckParameterNames(ToolConvert, raw); err != nil {
		return OfficeFileValue{}, err
	}
	// `InputFamily` rejects PDF for convert and recalculate.
	family, err := InputFamily(OperationConvert, args.Input)
	if err != nil {
		return OfficeFileValue{}, err
	}
	if err := CheckConversionArguments(args, family); err != nil {
		return OfficeFileValue{}, err
	}
	prepared, err := p.prepareInput(OperationConvert, args.Input, exec)
	if err != nil {
		return OfficeFileValue{}, err
	}
	return p.convertFile(exec.Signal, OperationConvert, args.Input, args.Format, args.Sheet, prepared)
}

// executeRecalculate runs `document_recalculate`.
func (p *plugin) executeRecalculate(args RecalculateArgs, exec *tools.ToolExecution) (OfficeFileValue, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return OfficeFileValue{}, err
	}
	if err := CheckParameterNames(ToolRecalculate, raw); err != nil {
		return OfficeFileValue{}, err
	}
	if _, err := InputFamily(OperationRecalculate, args.Input); err != nil {
		return OfficeFileValue{}, err
	}
	prepared, err := p.prepareInput(OperationRecalculate, args.Input, exec)
	if err != nil {
		return OfficeFileValue{}, err
	}
	return p.convertFile(exec.Signal, OperationRecalculate, args.Input, args.Format, nil, prepared)
}

// prepareInput resolves the calling Agent and the current Office service, then
// authorizes the read before a cache lookup. A missing service fails before any
// filesystem access.
func (p *plugin) prepareInput(operation OfficeOperationName, input string, exec *tools.ToolExecution) (preparedInput, error) {
	if exec.Agent == nil {
		return preparedInput{}, tools.NewToolContextUnavailableError(
			`cannot `+operation+` "`+input+`": Office tools run only in an Agent step`, nil)
	}
	kit := p.office()
	if kit == nil {
		return preparedInput{}, officeFailure(operation, input,
			officekit.NewOfficeKitError("unavailable", "The document converter is unavailable.", nil))
	}
	fs := p.fs()
	if fs == nil {
		return preparedInput{}, errors.New("tool-document: ctx.fs is not available")
	}
	directory, err := p.workingDirectory(exec)
	if err != nil {
		return preparedInput{}, err
	}
	target, info, err := readableInput(fs, input, directory, exec.Signal)
	if err != nil {
		return preparedInput{}, err
	}
	if err := authorizeContent(fs, target, info, exec.Signal); err != nil {
		return preparedInput{}, officeFailure(operation, target.DisplayPath, err)
	}
	return preparedInput{agent: exec.Agent, kit: kit, target: target,
		source: officeSource(fs, exec.Agent, target, info)}, nil
}

// workingDirectory ensures the Agent's working directory.
func (p *plugin) workingDirectory(exec *tools.ToolExecution) (string, error) {
	service, ok := p.ctx.Get(workingdirectory.Key)
	if !ok || service == nil {
		return "", errors.New("tool-document: ctx.workingDirectory is not available")
	}
	return service.Ensure(exec.Signal, exec.Agent)
}

// readableInput resolves an input through the filesystem backend and requires a
// regular file.
func readableInput(fs dshfs.FileSystem, input, directory string, signal context.Context) (dshfs.FsTarget, *dshfs.FsInfo, error) {
	target, err := fs.Resolve(signal, input, dshfs.ResolveOptions{Cwd: directory})
	if err != nil {
		return dshfs.FsTarget{}, nil, err
	}
	info, err := fs.Stat(signal, target)
	if err != nil {
		return dshfs.FsTarget{}, nil, err
	}
	if info == nil {
		return dshfs.FsTarget{}, nil, dshfs.NewFsError(`cannot read "`+target.DisplayPath+`": not found`, "FS_NOT_FOUND", nil)
	}
	if info.Type != "file" {
		return dshfs.FsTarget{}, nil, dshfs.NewFsError(`cannot read "`+target.DisplayPath+`": not a regular file`, "FS_NOT_REGULAR_FILE", nil)
	}
	return target, info, nil
}

// assertUnchanged refuses a source whose type or version differs from its
// authorizing stat.
func assertUnchanged(fs dshfs.FileSystem, target dshfs.FsTarget, info *dshfs.FsInfo, signal context.Context) error {
	current, err := fs.Stat(signal, target)
	if err != nil {
		return err
	}
	if current == nil || current.Type != "file" || current.Version != info.Version {
		return officekit.NewOfficeKitError("source-changed", "The source changed.", nil)
	}
	return nil
}

// authorizeContent confirms this call may read the source content before the
// Office service can answer from its cache.
func authorizeContent(fs dshfs.FileSystem, target dshfs.FsTarget, info *dshfs.FsInfo, signal context.Context) error {
	if _, err := fs.ReadByteRange(signal, target, dshfs.ByteRange{Offset: 0, Length: 1}); err != nil {
		return err
	}
	return assertUnchanged(fs, target, info, signal)
}

// officeSource is a deferred bounded read that refuses a source changed since
// its authorizing stat.
func officeSource(fs dshfs.FileSystem, who agent.Agent, target dshfs.FsTarget, info *dshfs.FsInfo) officekit.OfficeKitSource {
	key := string(mustJSON([]string{string(who.Session().ID()), fs.ProcessPath(target)}))
	source := officekit.OfficeKitSource{
		Key:     officekit.OfficeSourceKey(key),
		Version: string(info.Version),
		Read: func(signal context.Context, maxBytes int64) (officekit.SourceRead, error) {
			if err := assertUnchanged(fs, target, info, signal); err != nil {
				return officekit.SourceRead{}, err
			}
			bytes, err := fs.ReadBytes(signal, target, maxBytes)
			if err != nil {
				if codeOf(err) != "FS_TOO_LARGE" {
					return officekit.SourceRead{}, err
				}
				return officekit.SourceRead{}, officekit.NewOfficeKitError("input-too-large",
					"The source exceeds the reserved byte capacity.", err)
			}
			if err := assertUnchanged(fs, target, info, signal); err != nil {
				return officekit.SourceRead{}, err
			}
			return officekit.SourceRead{Bytes: bytes, Version: string(info.Version)}, nil
		},
	}
	if info.Size != nil {
		size := *info.Size
		source.Bytes = &size
	}
	return source
}

// mustJSON encodes a value the caller has already proven encodable.
func mustJSON(value any) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return encoded
}

// codeOf reads a `code` carrying error's code, if any.
func codeOf(err error) string {
	type coded interface{ ErrorCode() string }
	var value coded
	if errors.As(err, &value) {
		return value.ErrorCode()
	}
	return ""
}

// officeFailure is the model-facing failure for a classified Office service
// error, with the matching `OfficeToolError` code and the service error as
// cause; other failures pass through unchanged.
func officeFailure(verb, path string, err error, renderer ...string) error {
	var kitError *officekit.OfficeKitError
	if !errors.As(err, &kitError) {
		return err
	}
	requested := ""
	if len(renderer) > 0 {
		requested = renderer[0]
	}
	hint := ""
	switch kitError.Code {
	case "unavailable":
		if requested == "poppler" {
			hint = " Omit renderer, or choose libreoffice."
		} else {
			hint = " Tell the user this operation is unavailable, or retry later if the cause may be temporary; do not substitute system soffice, npx, or another converter."
		}
	case "busy":
		hint = " Retry after other document operations finish."
	case "output-too-large":
		if verb == OperationRender {
			hint = " Select fewer pages, a smaller range, or a lower dpi."
		}
	}
	return NewOfficeToolError(`cannot `+verb+` "`+path+`": `+kitError.Error()+hint, OfficeKitFailureCodes[string(kitError.Code)], kitError)
}

// render runs one `document_render` call.
func (p *plugin) render(signal context.Context, args RenderArgs, prepared preparedInput) (OfficeRenderValue, error) {
	fs := p.fs()
	displayPath := prepared.target.DisplayPath
	attachments, ok := p.ctx.Get(attachment.Key)
	if !ok || attachments == nil {
		return OfficeRenderValue{}, tools.NewToolContextUnavailableError(
			`cannot render "`+displayPath+`": no attachment service is mounted`, nil)
	}
	if err := assertRenderRoute(p.ctx, prepared.agent, signal, displayPath); err != nil {
		return OfficeRenderValue{}, err
	}
	limits := attachments.ImageLimits()
	request := officekit.OfficeImagesRequest{
		Extension:    officekit.OfficeImageInputExtension(ExtensionOf(args.Input)),
		Source:       prepared.source,
		MaxImages:    min(p.config.MaxImages, limits.MaxImagesPerMessage),
		MaxPixels:    min64(p.config.MaxImagePixels, int64(limits.MaxImagePixels)),
		MaxDimension: min(p.config.MaxImageDimension, limits.MaxImageDimension),
		MaxBytes:     min64(p.config.MaxImageBytes, int64(limits.MaxMessageImageBytes)),
	}
	if args.Pages != nil {
		request.Pages = args.Pages
	}
	if args.Sheet != nil {
		request.Sheet = *args.Sheet
	}
	if args.Range != nil {
		request.Range = *args.Range
	}
	if args.DPI != nil {
		request.DPI = *args.DPI
	}
	if args.Renderer != nil {
		request.Renderer = officekit.DocumentRenderer(*args.Renderer)
	}
	result, err := prepared.kit.RenderImages(signal, request)
	if err != nil {
		renderer := ""
		if args.Renderer != nil {
			renderer = *args.Renderer
		}
		return OfficeRenderValue{}, officeFailure(OperationRender, displayPath, err, renderer)
	}
	for _, image := range result.Images {
		if int64(len(image.PNG)) > int64(limits.MaxImageBytes) {
			return OfficeRenderValue{}, NewOfficeToolError(
				`cannot render "`+displayPath+`": an image exceeds the `+itoa(limits.MaxImageBytes)+`-byte image limit; select a smaller range or a lower dpi`,
				CodeOutputTooLarge, nil)
		}
	}
	stem := path.Base(strings.ReplaceAll(displayPath, `\`, "/"))
	inputs := make([]attachment.SaveImageAttachment, 0, len(result.Images))
	for index, image := range result.Images {
		name := stem + "-" + itoa(index+1) + ".png"
		inputs = append(inputs, attachment.SaveImageAttachment{Data: image.PNG, MediaType: attachment.MediaPNG, Name: &name})
	}
	refs, err := attachments.SaveImages(inputs)
	if err != nil {
		if !attachment.IsAttachmentError(err) {
			return OfficeRenderValue{}, err
		}
		return OfficeRenderValue{}, attachment.NewAttachmentError(`cannot render "`+displayPath+`": `+err.Error(), attachment.CodeOf(err), err)
	}
	images := make([]OfficeRenderedImage, 0, len(result.Images))
	for index, image := range result.Images {
		ref := refs[index]
		if ref.MediaType == attachment.MediaGIF {
			return OfficeRenderValue{}, errors.New(`cannot render "` + displayPath + `": the attachment service stored a rendered PNG as GIF`)
		}
		item := OfficeRenderedImage{
			AttachmentID: string(ref.AttachmentID), MediaType: ref.MediaType, Bytes: ref.Bytes,
			Width: ref.Width, Height: ref.Height, OriginalDimensions: ref.OriginalDimensions,
		}
		if image.Page != 0 {
			page := image.Page
			item.Page = &page
		}
		item.Sheet = image.Sheet
		item.Range = image.Range
		images = append(images, item)
	}
	return OfficeRenderValue{
		Operation: OperationRender, Path: fs.ProcessPath(prepared.target), PageCount: result.PageCount,
		DPI: result.DPI, MissingFonts: result.MissingFonts, Renderer: string(result.Renderer), Images: images,
	}, nil
}

// assertRenderRoute requires the calling model route to declare image input.
func assertRenderRoute(ctx cordis.Context, who agent.Agent, signal context.Context, displayPath string) error {
	llmService, ok := ctx.Get(llm.Key)
	if !ok || llmService == nil {
		return tools.NewToolContextUnavailableError(
			`cannot render "`+displayPath+`": the current model route could not be resolved`, nil)
	}
	options := who.Options()
	provider := options.Provider
	model := options.Model
	if header := who.Session().RequestHeader(); header != nil {
		if header.Config.Provider != "" {
			provider = header.Config.Provider
		}
		if header.Config.Model != "" {
			model = header.Config.Model
		}
	}
	if provider == "" || model == "" {
		return tools.NewToolContextUnavailableError(
			`cannot render "`+displayPath+`": the current model route could not be resolved`, nil)
	}
	info, err := llmService.ResolveModelInfo(signal, provider, model)
	if err != nil {
		return tools.NewToolContextUnavailableError(
			`cannot render "`+displayPath+`": the current model route could not be resolved`, &routeError{message: err.Error()})
	}
	for _, modality := range info.InputModalities {
		if modality == llm.ModalityImage {
			return nil
		}
	}
	return NewOfficeToolError(`cannot render "`+displayPath+`": model "`+model+`" does not accept images`,
		CodeModelDoesNotSupportImage, nil)
}

// routeError keeps the resolution failure as a cause without changing the
// model-facing message.
type routeError struct{ message string }

func (e *routeError) Error() string { return e.message }

// convertFile runs one `document_convert` or `document_recalculate` call.
func (p *plugin) convertFile(signal context.Context, operation OfficeOperationName, input, format string, sheet *string, prepared preparedInput) (OfficeFileValue, error) {
	fs := p.fs()
	displayPath := prepared.target.DisplayPath
	if _, ok := fs.ProcessPathFromHostPath(prepared.kit.OutputDirectory); !ok {
		return OfficeFileValue{}, NewOfficeToolError(
			`cannot `+operation+` "`+displayPath+`": converted files are not available when the workspace is on a remote host`,
			CodeUnsupportedRemoteWorkspc, nil)
	}
	output := officekit.OfficeOutputTarget{Owner: p.outputOwner(prepared.agent), Name: fileStem(displayPath) + "." + format}
	var (
		result officekit.OfficeFileResult
		err    error
	)
	if operation == OperationConvert {
		request := officekit.OfficeConversionRequest{
			Extension: officekit.OfficeDocumentExtension(ExtensionOf(input)),
			Format:    officekit.OfficeConversionFormat(format),
			Source:    prepared.source,
			Output:    output,
		}
		if sheet != nil {
			request.Sheet = *sheet
		}
		result, err = prepared.kit.ConvertTo(signal, request)
	} else {
		result, err = prepared.kit.Recalculate(signal, officekit.OfficeRecalculationRequest{
			Extension: officekit.OfficeWorkbookExtension(ExtensionOf(input)),
			Format:    officekit.OfficeRecalculationFormat(format),
			Source:    prepared.source,
			Output:    output,
		})
	}
	if err != nil {
		return OfficeFileValue{}, officeFailure(operation, displayPath, err)
	}
	file, ok := fs.ProcessPathFromHostPath(result.Path)
	if !ok {
		return OfficeFileValue{}, NewOfficeToolError(
			`cannot `+operation+` "`+displayPath+`": converted files are not available when the workspace is on a remote host`,
			CodeUnsupportedRemoteWorkspc, nil)
	}
	return OfficeFileValue{
		Operation: operation, Path: fs.ProcessPath(prepared.target), File: file, Format: format,
		Bytes: result.Bytes, PageCount: result.PageCount, MissingFonts: result.MissingFonts,
	}, nil
}

// outputOwner is the output-store owner for a conversion: the root Session of
// the caller's subagent tree, so a subagent's output stays until the
// conversation that delegated it ends.
func (p *plugin) outputOwner(who agent.Agent) string {
	service, ok := p.ctx.Get(subagent.Key)
	if !ok || service == nil {
		return string(who.Session().ID())
	}
	root, err := service.RootOf(who)
	if err == nil {
		return string(root.Session().ID())
	}
	var subagentError *subagent.SubagentError
	if errors.As(err, &subagentError) && subagentError.Code == "UNAUTHORIZED" {
		return string(who.Session().ID())
	}
	panic(err)
}

// min returns the smaller of two ints.
func min(left, right int) int {
	if right < left {
		return right
	}
	return left
}

// min64 returns the smaller of two int64s.
func min64(left, right int64) int64 {
	if right < left {
		return right
	}
	return left
}

// fileStem is the basename of a path without its final extension.
func fileStem(displayPath string) string {
	base := path.Base(strings.ReplaceAll(displayPath, `\`, "/"))
	if dot := strings.LastIndex(base, "."); dot > 0 {
		return base[:dot]
	}
	return base
}
