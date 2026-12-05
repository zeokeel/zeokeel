// Port of DSH packages/lsp/lsp/src/index.ts.
//
// Service Definition for the LSP capability seam (`ctx.lsp`): a
// language-server provider registry and per-query, order-independent
// selection over normalized goToDefinition/findReferences/goToImplementation/
// hover queries. A provider reserves a branded id and an exclusive set of
// file extensions atomically; its disposer releases every reservation
// together.

package lsp

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// ServiceName is the DSH service name.
const ServiceName = "lsp"

// Key is the `lsp` service key.
var Key = cordis.NewServiceKey[*Lsp](ServiceName)

// LspError is the structured LSP failure with a stable Code: the seam raises
// LSP_INVALID_PROVIDER, LSP_CONFLICT, and LSP_UNAVAILABLE; providers raise
// LSP_DISPOSED, LSP_UNSUPPORTED_OPERATION, and LSP_MALFORMED_RESPONSE. The
// code set stays open.
type LspError struct {
	*dsherror.HarnessError
}

// NewLspError builds an LspError (DSH `new LspError(message, code, { cause })`).
func NewLspError(message, code string, cause error) *LspError {
	return &LspError{HarnessError: dsherror.Named("LspError", message, code, cause)}
}

// Unwrap exposes the HarnessError (and through it the cause).
func (e *LspError) Unwrap() error { return e.HarnessError }

// FinalExtension extracts a file's final extension as a normalized,
// lowercase, leading-dot key (`Foo.TS` → `.ts`, `foo.d.ts` → `.ts`). It
// returns "" for a name with no extension or a leading-dot dotfile. Splits on
// both `/` and `\`.
func FinalExtension(filePath string) string {
	lastSlash := max(strings.LastIndex(filePath, "/"), strings.LastIndex(filePath, "\\"))
	base := filePath
	if lastSlash >= 0 {
		base = filePath[lastSlash+1:]
	}
	dot := strings.LastIndex(base, ".")
	if dot <= 0 {
		return ""
	}
	return strings.ToLower(base[dot:])
}

// extensionPattern is a well-formed normalized extension.
var extensionPattern = regexp.MustCompile(`^\.[^./\\]+$`)

type route struct {
	provider   LspProvider
	languageID string
}

// Lsp is `ctx.lsp`: the id reservations and the extension→route table, both
// populated and cleared together per provider.
type Lsp struct {
	mu          sync.Mutex
	providerIDs map[LspProviderId]bool
	routes      map[string]route
}

// NewLsp constructs an empty seam.
func NewLsp() *Lsp {
	return &Lsp{providerIDs: map[LspProviderId]bool{}, routes: map[string]route{}}
}

// Name implements the service's name.
func (*Lsp) Name() string { return ServiceName }

// RegisterProvider registers provider on the calling fiber ctx, atomically
// reserving its id and every normalized extension. Any conflict or invalid
// input publishes nothing and fails with an LspError; the returned disposer
// releases all reservations and is also run when ctx's fiber unloads.
func (l *Lsp) RegisterProvider(ctx cordis.Context, provider LspProvider) (func(), error) {
	id := provider.ID()
	if strings.TrimSpace(string(id)) == "" {
		return nil, NewLspError("an LSP provider id must be a non-empty string", "LSP_INVALID_PROVIDER", nil)
	}
	l.mu.Lock()
	taken := l.providerIDs[id]
	l.mu.Unlock()
	if taken {
		return nil, NewLspError(fmt.Sprintf("an LSP provider with id \"%s\" is already registered", string(id)), "LSP_CONFLICT", nil)
	}
	mapping := provider.ExtensionToLanguage()
	if len(mapping) == 0 {
		return nil, NewLspError(fmt.Sprintf("LSP provider \"%s\" registers no file extensions", string(id)), "LSP_INVALID_PROVIDER", nil)
	}
	raws := make([]string, 0, len(mapping))
	for raw := range mapping {
		raws = append(raws, raw)
	}
	sort.Strings(raws)
	pending := map[string]route{}
	order := []string{}
	for _, raw := range raws {
		languageID := mapping[raw]
		ext := normalizeExtension(raw)
		if !extensionPattern.MatchString(ext) {
			return nil, NewLspError(fmt.Sprintf("LSP provider \"%s\" maps an invalid extension \"%s\"", string(id), raw), "LSP_INVALID_PROVIDER", nil)
		}
		if strings.TrimSpace(languageID) == "" {
			return nil, NewLspError(fmt.Sprintf("LSP provider \"%s\" maps extension \"%s\" to an empty language id", string(id), ext), "LSP_INVALID_PROVIDER", nil)
		}
		if _, dup := pending[ext]; dup {
			return nil, NewLspError(fmt.Sprintf("LSP provider \"%s\" maps extension \"%s\" more than once", string(id), ext), "LSP_INVALID_PROVIDER", nil)
		}
		pending[ext] = route{provider: provider, languageID: languageID}
		order = append(order, ext)
	}
	var failure error
	disposer, err := ctx.EffectLabeled("lsp.registerProvider()", func() cordis.Effect {
		l.mu.Lock()
		defer l.mu.Unlock()
		// Re-check under the lock: registration is all-or-nothing.
		if l.providerIDs[id] {
			failure = NewLspError(fmt.Sprintf("an LSP provider with id \"%s\" is already registered", string(id)), "LSP_CONFLICT", nil)
			return nil
		}
		for _, ext := range order {
			if _, owned := l.routes[ext]; owned {
				failure = NewLspError(fmt.Sprintf("extension \"%s\" is already handled by another LSP provider", ext), "LSP_CONFLICT", nil)
				return nil
			}
		}
		l.providerIDs[id] = true
		for _, ext := range order {
			l.routes[ext] = pending[ext]
		}
		return cordis.Effect{func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			delete(l.providerIDs, id)
			for _, ext := range order {
				delete(l.routes, ext)
			}
		}}
	})
	if err != nil {
		return nil, err
	}
	if failure != nil {
		disposer.Dispose()
		return nil, failure
	}
	return disposer.Dispose, nil
}

// Query selects a provider by the file's final extension and runs one query.
// Selection is per-query and order-independent; no match fails with
// LSP_UNAVAILABLE. signal (may be nil) is forwarded verbatim.
func (l *Lsp) Query(signal context.Context, request LspQueryRequest) (LspQueryResult, error) {
	l.mu.Lock()
	selected, ok := l.routes[FinalExtension(request.FilePath)]
	l.mu.Unlock()
	if !ok {
		return LspQueryResult{}, NewLspError(fmt.Sprintf("no LSP provider handles \"%s\"", request.FilePath), "LSP_UNAVAILABLE", nil)
	}
	return selected.provider.Query(signal, LspProviderQuery{LspQueryRequest: request, LanguageId: selected.languageID})
}

// normalizeExtension lowercases an extension and ensures a leading dot.
func normalizeExtension(ext string) string {
	lower := strings.ToLower(ext)
	if strings.HasPrefix(lower, ".") {
		return lower
	}
	return "." + lower
}

// Plugin is the Loader row `@deepseek-ai/dsh-lsp` (DSH default export Lsp).
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return PackageName }

// Activate provides `lsp`.
func (Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(Key, NewLsp())
	return err
}
