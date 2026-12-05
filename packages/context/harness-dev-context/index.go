// Port of DSH packages/context/harness-dev-context/src/index.ts.
//
// Model context for an agent that can inspect and extend the DeepSeek Harness
// serving its Web GUI. It registers path- and URL-free prompt sections and
// states the current implementation checkout and Web GUI URL as runtime
// context, so a process started from another checkout, port, or installation
// leaves the system prompt unchanged. A Session whose admitted prompt holds
// the paragraphs that embedded those values keeps them verbatim, so resuming
// it never rewrites its logged prompt.

package harnessdevcontext

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	webapp "github.com/zeokeel/zeokeel/packages/bundle/web-app"
	"github.com/zeokeel/zeokeel/packages/core/session"
	systemprompt "github.com/zeokeel/zeokeel/packages/core/system-prompt"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
)

// Name is the stable Cordis plugin name.
const Name = "harness-dev-context"

// Inject is the prompt registries, the projection registry, and the Web GUI
// whose URL the model learns.
var Inject = []string{systemprompt.ServiceName, sessionprojection.ServiceName, "webApp"}

// SourceRoot is this installation's root: DSH resolves four directories above
// the package's source entry; the Go port resolves the module root above this
// package's source directory (the executable's directory when the binary
// carries no absolute source paths). It ends in a separator, as DSH's
// `fileURLToPath` of a directory URL does.
var SourceRoot = sourceRoot()

func sourceRoot() string {
	if _, file, _, ok := runtime.Caller(0); ok && filepath.IsAbs(file) {
		return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..")) + string(filepath.Separator)
	}
	if executable, err := os.Executable(); err == nil {
		return filepath.Dir(executable) + string(filepath.Separator)
	}
	return string(filepath.Separator)
}

// harnessSource is the prompt-section and runtime-context name for the
// implementation checkout.
const harnessSource = "harness:source"

// webSurface is the prompt-section and runtime-context name for the Web GUI
// orientation and its URL.
const webSurface = "app:web-surface"

const harnessSourceGuidance = "The checkout location and current working directory are separate values and may differ; " +
	"never infer the working directory from the checkout path. Use pwd to determine the current working directory. " +
	"Use this checkout only to inspect or extend DSH itself."

const harnessSourcePrompt = "The runtime context names the DeepSeek Harness implementation checkout. " + harnessSourceGuidance

const webSurfaceGuidance = "When the user refers to \"this page\", \"this GUI\", or \"this app\" without naming another target, they mean this GUI. " +
	"The browser provides no implicit DOM, route, or screenshot context. " +
	"The client-plugin HMR receiver is active, but client-plugin changes reload without a refresh only while " +
	"`pnpm run dev:web` is also running from this same checkout to rebuild their bundles; verify that watcher before promising automatic updates. " +
	"Every other change — the apps/web shell and plain packages — requires rebuilding the affected Web artifacts and verifying this existing URL after a page refresh. " +
	"Starting another server does not update this GUI. " +
	"The apps/web Vite entry builds the shell but is not a standalone application because only dsh web injects window.__DSH_BOOT__. " +
	"Do not start a replacement server unless the user asks; if one is needed, use a managed background job and verify its exact URL."

const webSurfacePrompt = "You are interacting with the user through the DeepSeek Harness Web GUI whose URL the runtime context names. " + webSurfaceGuidance

// legacy is the fixed text around the value in a paragraph that embedded it,
// frozen as those releases rendered it: never edit these together with the
// current guidance, or Sessions holding the earlier paragraphs stop matching
// and rewrite their logged prompt.
type legacy struct{ prefix, suffix string }

var legacySource = legacy{
	prefix: "The DeepSeek Harness implementation checkout is at ",
	suffix: ". The checkout location and current working directory are separate values and may differ; " +
		"never infer the working directory from this path. Use pwd to determine the current working directory. " +
		"Use this checkout only to inspect or extend DSH itself.",
}

// The frozen copy repeats today's guidance on purpose; the two may diverge.
var legacyWebSurface = legacy{
	prefix: "You are interacting with the user through the DeepSeek Harness Web GUI at ",
	suffix: ". When the user refers to \"this page\", \"this GUI\", or \"this app\" without naming another target, they mean this GUI. " +
		"The browser provides no implicit DOM, route, or screenshot context. " +
		"The client-plugin HMR receiver is active, but client-plugin changes reload without a refresh only while " +
		"`pnpm run dev:web` is also running from this same checkout to rebuild their bundles; verify that watcher before promising automatic updates. " +
		"Every other change — the apps/web shell and plain packages — requires rebuilding the affected Web artifacts and verifying this existing URL after a page refresh. " +
		"Starting another server does not update this GUI. " +
		"The apps/web Vite entry builds the shell but is not a standalone application because only dsh web injects window.__DSH_BOOT__. " +
		"Do not start a replacement server unless the user asks; if one is needed, use a managed background job and verify its exact URL.",
}

// LegacyPromptKey is the host-only projection key of the value-bearing
// paragraphs a Session admitted.
const LegacyPromptKey = "harnessDevLegacyPrompt"

// LegacyPrompt is the value-bearing paragraphs of the latest nonempty system
// prompt a Session committed; nil where it has none.
type LegacyPrompt struct {
	Source *string `json:"source"`
	Web    *string `json:"web"`
}

// decodeLegacyPrompt is the zod `{source: string|null, web: string|null}`
// state schema.
func decodeLegacyPrompt(raw json.RawMessage) (LegacyPrompt, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return LegacyPrompt{}, errors.New("harness-dev-context: state must be an object")
	}
	var state LegacyPrompt
	for key, target := range map[string]**string{"source": &state.Source, "web": &state.Web} {
		value, ok := fields[key]
		if !ok {
			return LegacyPrompt{}, errors.New("harness-dev-context: state." + key + " is required")
		}
		if string(value) == "null" {
			continue
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return LegacyPrompt{}, errors.New("harness-dev-context: state." + key + " must be a string or null")
		}
		*target = &text
	}
	return state, nil
}

// legacyParagraph is the complete single-line paragraph between prefix and
// suffix, or nil when the prompt has none.
func legacyParagraph(prompt string, l legacy) *string {
	start := strings.Index(prompt, l.prefix)
	if start < 0 {
		return nil
	}
	end := strings.Index(prompt[start+len(l.prefix):], l.suffix)
	if end < 0 {
		return nil
	}
	paragraph := prompt[start : start+len(l.prefix)+end+len(l.suffix)]
	if strings.Contains(paragraph, "\n") {
		return nil
	}
	return &paragraph
}

func sameText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// FoldLegacyPrompt preserves legacy paragraphs until that section explicitly
// changes or retires.
func FoldLegacyPrompt(state LegacyPrompt, event session.SessionEvent) LegacyPrompt {
	if event.Type != session.EventSystemMessage {
		return state
	}
	data, err := session.DecodeData[session.SystemMessageData](event)
	if err != nil {
		return state
	}
	content, metadata := data.Message.Content, data.Message.Source
	if metadata.Sections == nil {
		var text strings.Builder
		for _, block := range content {
			if block.Type == llm.BlockText {
				text.WriteString(block.Text)
			}
		}
		if text.Len() == 0 {
			return state
		}
		source := legacyParagraph(text.String(), legacySource)
		web := legacyParagraph(text.String(), legacyWebSurface)
		if sameText(source, state.Source) && sameText(web, state.Web) {
			return state
		}
		return LegacyPrompt{Source: source, Web: web}
	}
	source, web := state.Source, state.Web
	if metadata.Reset {
		source, web = nil, nil
	}
	for _, section := range metadata.Sections {
		if section.Name != harnessSource && section.Name != webSurface {
			continue
		}
		if section.State == "retired" {
			if section.Name == harnessSource {
				source = nil
			} else {
				web = nil
			}
			continue
		}
		text := ""
		if section.ContentIndex != nil && *section.ContentIndex >= 0 && *section.ContentIndex < len(content) {
			text = content[*section.ContentIndex].Text
		}
		if section.Name == harnessSource {
			source = legacyParagraph(text, legacySource)
		} else {
			web = legacyParagraph(text, legacyWebSurface)
		}
	}
	if sameText(source, state.Source) && sameText(web, state.Web) {
		return state
	}
	return LegacyPrompt{Source: source, Web: web}
}

// Projection is the host-only projection unit keeping a Session's admitted
// paragraphs.
func Projection() sessionprojection.ProjectionDefinition[LegacyPrompt] {
	return sessionprojection.ProjectionDefinition[LegacyPrompt]{
		Key:          LegacyPromptKey,
		StateVersion: 2,
		StateSchema:  decodeLegacyPrompt,
		Init:         func(session.SessionHeader, session.SessionLogOffset) LegacyPrompt { return LegacyPrompt{} },
		Apply:        FoldLegacyPrompt,
	}
}

// advertisedURL reads the Web GUI URL (DSH `ctx.webApp.getAdvertisedUrl()`);
// a test seam.
var advertisedURL = func(ctx cordis.Context) (string, error) {
	app, ok := cordis.Get(ctx, webapp.WebAppKey)
	if !ok || app == nil {
		return "", errors.New("harness-dev-context: the webApp service is unavailable")
	}
	return app.GetAdvertisedURL()
}

// Plugin registers the two sections, their runtime-context values, and the
// projection that keeps a Session's admitted paragraphs.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject implements cordis.Plugin (DSH `inject`).
func (*Plugin) Inject() []string { return Inject }

// Activate implements cordis.Plugin (DSH `apply`).
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	handle, err := sessionprojection.Register(ctx, Projection())
	if err != nil {
		return err
	}
	prompts, err := cordis.Require(ctx, systemprompt.Key)
	if err != nil {
		return err
	}
	admitted := func(context *systemprompt.AssembleContext) LegacyPrompt {
		if context == nil || context.Session == nil {
			return LegacyPrompt{}
		}
		return handle.StateOf(context.Session)
	}
	noInterpolate := false
	sourceRetirement := "The harness-development instructions no longer apply."
	if _, err := prompts.Section(ctx, systemprompt.PromptSection{
		Name: harnessSource, Order: prompts.GetSectionOrder("HARNESS_SOURCE"), Interpolate: &noInterpolate,
		TextFunc: func(context *systemprompt.AssembleContext) string {
			if source := admitted(context).Source; source != nil {
				return *source
			}
			return harnessSourcePrompt
		},
		Retirement: &sourceRetirement,
	}); err != nil {
		return err
	}
	if _, err := prompts.Context(ctx, systemprompt.PromptContext{
		Name: harnessSource, Order: prompts.GetContextOrder("HARNESS_SOURCE"), Interpolate: &noInterpolate,
		Text: "Current DeepSeek Harness implementation checkout: " + jsonString(SourceRoot) + ".",
	}); err != nil {
		return err
	}
	webRetirement := "The Web-client development instructions no longer apply."
	if _, err := prompts.Section(ctx, systemprompt.PromptSection{
		Name: webSurface, Order: prompts.GetSectionOrder("WEB_SURFACE"), Interpolate: &noInterpolate,
		TextFunc: func(context *systemprompt.AssembleContext) string {
			if web := admitted(context).Web; web != nil {
				return *web
			}
			return webSurfacePrompt
		},
		Retirement: &webRetirement,
	}); err != nil {
		return err
	}
	_, err = prompts.Context(ctx, systemprompt.PromptContext{
		Name: webSurface, Order: prompts.GetContextOrder("WEB_SURFACE"), Interpolate: &noInterpolate,
		TextFunc: func(*systemprompt.AssembleContext) string {
			url, _ := advertisedURL(ctx)
			return "Current DeepSeek Harness Web GUI URL: " + jsonString(url) + "."
		},
	})
	return err
}

// jsonString is JSON.stringify for one string.
func jsonString(value string) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return string(bytes.TrimSuffix(buffer.Bytes(), []byte("\n")))
}
