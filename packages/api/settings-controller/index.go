// Port of DSH packages/api/settings-controller/src/index.ts.
//
// Host Remote owner for the configuration surfaces over the settings-domain
// seams. Two namespaces: `settings`, the redacted reads and writes of
// `ctx.settings`, owned by the class below; and `credentials`, mounted from
// here as its own plugin (see credentials.go).

package settingscontroller

import (
	"context"
	"errors"
	"fmt"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/settings/settings"
	nativecommand "github.com/zeokeel/zeokeel/packages/util/native-command"
)

// ServiceName is the Cordis service name of the settings Remote owner
// (`ctx.settingsController`).
const ServiceName = "settingsController"

// Namespace is the Remote wire namespace this owner serves.
const Namespace = "settings"

// Key resolves the settings Remote owner.
var Key = cordis.NewServiceKey[*SettingsController](ServiceName)

// settingsServiceAbsent is the actionable diagnostic answered while the
// composition mounts no settings provider (DSH text verbatim).
const settingsServiceAbsent = "settings service is absent: mount @deepseek-ai/dsh-settings with @deepseek-ai/dsh-config-editor in the profile composition"

// Write modes of `write` (DSH's `mode` union).
const (
	modeUpdate  = "update"
	modeReplace = "replace"
	modeMutate  = "mutate"
)

// Forms is the settings-domain seam this controller writes through: the DSH
// type `SettingsForms` of @deepseek-ai/dsh-settings.
//
// `*settings.SettingsForms` is the production implementation. The interface
// exists because a Go test cannot spy on a service method the way DSH's
// `vi.spyOn(ctx.settings, …)` does (see Internals.Forms).
type Forms interface {
	// Describe projects every profile plugin entry, redacted on request.
	Describe(options settings.SettingsDescribeOptions) ([]settings.SettingsDescriptor, error)
	// Update merges a patch into one namespace's stored user section.
	Update(ns string, patch any, expectedRevision *int) error
	// Replace replaces one namespace's stored user section wholesale.
	Replace(ns string, section any, expectedRevision *int) error
	// Mutate applies path-addressed edits to one namespace's user section.
	Mutate(ns string, ops []settings.SettingsPathOp, expectedRevision *int) error
	// PrepareDocument locates the provider-owned settings document.
	PrepareDocument() (string, error)
	// Writable reports whether the active profile accepts form edits.
	Writable() bool
}

// Internals are the Host integrations a direct unit test replaces
// (DSH `SettingsControllerInternals`), plus the seam override Go needs in
// place of a method spy.
type Internals struct {
	// OpenTextFile is the Host text-editor integration used to open the
	// settings document; nil uses os native-command's text-editor opener.
	OpenTextFile func(ctx context.Context, path string) error
	// Forms replaces the `settings` service for tests that must drive seam
	// behaviour the real service cannot produce (a namespace removed between
	// a write and the following read, a preparation still pending). Nil reads
	// the live `settings` service.
	Forms Forms
}

// Plugin mounts the `settings` Remote namespace and, beside it, the
// `credentials` namespace.
type Plugin struct {
	// Internals replace the Host integrations (tests).
	Internals Internals
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "SettingsController" }

// Activate implements cordis.Plugin. DSH declares no static inject: both
// namespaces stay registered when a provider is absent so calls can return
// the configuration API's actionable missing-provider diagnostic.
func (p *Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	controller := &SettingsController{ctx: ctx, internals: p.Internals}
	if _, err := ctx.Provide(Key, controller); err != nil {
		return err
	}
	if _, err := ctx.Plugin(&CredentialsPlugin{}, nil); err != nil {
		return err
	}
	_, err := gateway.Register(ctx, settingsMethods...)
	return err
}

type noArgs struct{}

// updateArgs is the wire argument list of `settings/update`: (ns, patch,
// expectedRevision).
type updateArgs struct {
	NS               string         `remote:"ns"`
	Patch            map[string]any `remote:"patch"`
	ExpectedRevision *float64       `remote:"expectedRevision,optional"`
}

// replaceArgs is the wire argument list of `settings/replace`: (ns, section,
// expectedRevision).
type replaceArgs struct {
	NS               string         `remote:"ns"`
	Section          map[string]any `remote:"section"`
	ExpectedRevision *float64       `remote:"expectedRevision,optional"`
}

// mutateArgs is the wire argument list of `settings/mutate`: (ns, ops,
// expectedRevision).
type mutateArgs struct {
	NS               string       `remote:"ns"`
	Ops              []pathOpWire `remote:"ops"`
	ExpectedRevision *float64     `remote:"expectedRevision,optional"`
}

// pathOpWire is one wire path-addressed edit: the `set` arm carries a value,
// the `unset` arm does not (DSH `SettingsPathOpView` union).
type pathOpWire struct {
	Op    string   `json:"op"`
	Path  []string `json:"path"`
	Value any      `json:"value"`
}

// SettingsController is the Host service backing the `settings` Remote
// namespace. Every remote read uses RedactSecrets, so a `role('secret')`
// field cannot ride a response. Writes expose the settings service's merge,
// replacement, and path-addressed operations, and classify every provider
// refusal as `settings/conflict` or `settings/rejected` with the service's
// message.
type SettingsController struct {
	ctx       cordis.Context
	internals Internals
}

// Describe describes every registered namespace for a configuration page:
// redacted layered values plus the serialized schema the page renders its
// form from.
func (c *SettingsController) Describe() (settings.SettingsDescribeValue, error) {
	forms, err := c.provider()
	if err != nil {
		return settings.SettingsDescribeValue{}, err
	}
	descriptors, err := forms.Describe(settings.SettingsDescribeOptions{RedactSecrets: true})
	if err != nil {
		return settings.SettingsDescribeValue{}, err
	}
	namespaces := make([]settings.SettingsNamespaceView, 0, len(descriptors))
	for _, descriptor := range descriptors {
		namespaces = append(namespaces, namespaceView(descriptor))
	}
	return settings.SettingsDescribeValue{
		Writable:    forms.Writable(),
		HasDocument: true,
		Namespaces:  namespaces,
	}, nil
}

// Update merges a patch into one namespace's stored user section.
func (c *SettingsController) Update(ns string, patch map[string]any, expectedRevision *float64) (settings.SettingsNamespaceView, error) {
	return c.write(ns, modeUpdate, patch, expectedRevision)
}

// Replace replaces one namespace's stored user section wholesale.
func (c *SettingsController) Replace(ns string, section map[string]any, expectedRevision *float64) (settings.SettingsNamespaceView, error) {
	return c.write(ns, modeReplace, section, expectedRevision)
}

// Mutate applies path-addressed edits to one namespace's user section,
// resolved against the section as stored rather than against whatever the
// caller last read, then answers with that namespace's new redacted view.
func (c *SettingsController) Mutate(ns string, ops []pathOpWire, expectedRevision *float64) (settings.SettingsNamespaceView, error) {
	return c.write(ns, modeMutate, ops, expectedRevision)
}

// OpenSettingsDocument materializes the provider-owned settings document and
// opens it in a native text editor.
//
// DSH reads the AbortSignal afresh after each awaited call; the Go port reads
// the invocation signal the same way, and hands the same signal to the native
// command so an abort terminates it.
func (c *SettingsController) OpenSettingsDocument(signal context.Context) (SettingsDocumentOpenValue, error) {
	forms, err := c.provider()
	if err != nil {
		return SettingsDocumentOpenValue{}, err
	}
	if aborted(signal) {
		return SettingsDocumentOpenValue{}, gateway.NewRemoteError(gateway.CodeCancelled, "settings document open was aborted", map[string]any{})
	}
	path, err := forms.PrepareDocument()
	if err != nil {
		if aborted(signal) {
			return SettingsDocumentOpenValue{}, gateway.NewRemoteError(gateway.CodeCancelled, "settings document preparation was aborted", map[string]any{})
		}
		failure := gateway.NewRemoteError(gateway.CodeInternal, "settings document preparation failed: "+messageOf(err), map[string]any{})
		failure.Cause = err
		return SettingsDocumentOpenValue{}, failure
	}
	if aborted(signal) {
		return SettingsDocumentOpenValue{}, gateway.NewRemoteError(gateway.CodeCancelled, "settings document open was aborted", map[string]any{})
	}
	if err := c.openTextFile(signal, path); err != nil {
		if aborted(signal) {
			return SettingsDocumentOpenValue{}, gateway.NewRemoteError(gateway.CodeCancelled, "settings document open was aborted", map[string]any{})
		}
		failure := gateway.NewRemoteError(gateway.CodeInternal, "path open failed: "+messageOf(err), map[string]any{})
		failure.Cause = err
		return SettingsDocumentOpenValue{}, failure
	}
	return SettingsDocumentOpenValue{Opened: true}, nil
}

// write validates the namespace, applies one seam write, and answers the
// namespace's redacted view after the write.
func (c *SettingsController) write(ns, mode string, input any, expectedRevision *float64) (settings.SettingsNamespaceView, error) {
	if ns == "" {
		return settings.SettingsNamespaceView{}, invalidPayload("settings."+mode, tooSmallIssue("ns", "string"))
	}
	forms, err := c.provider()
	if err != nil {
		return settings.SettingsNamespaceView{}, err
	}
	expected := revisionOf(expectedRevision)
	switch mode {
	case modeUpdate:
		err = forms.Update(ns, input, expected)
	case modeReplace:
		err = forms.Replace(ns, input, expected)
	default:
		err = forms.Mutate(ns, pathOps(input.([]pathOpWire)), expected)
	}
	if err != nil {
		return settings.SettingsNamespaceView{}, rejected(ns, err)
	}
	descriptors, err := forms.Describe(settings.SettingsDescribeOptions{RedactSecrets: true})
	if err != nil {
		return settings.SettingsNamespaceView{}, err
	}
	for _, descriptor := range descriptors {
		if descriptor.NS == ns {
			return namespaceView(descriptor), nil
		}
	}
	// The write committed but the namespace vanished before this read: only a
	// concurrent registrant disposal can produce it.
	return settings.SettingsNamespaceView{}, gateway.NewRemoteError(
		gateway.CodeInternal,
		fmt.Sprintf("settings namespace %q was disposed after the %s", ns, mode),
		map[string]any{},
	)
}

// provider resolves the optional settings provider or reports how to supply
// it.
func (c *SettingsController) provider() (Forms, error) {
	if c.internals.Forms != nil {
		return c.internals.Forms, nil
	}
	forms, ok := c.ctx.Get(settings.Key)
	if !ok || forms == nil {
		return nil, gateway.NewRemoteError(gateway.CodeInternal, settingsServiceAbsent, map[string]any{})
	}
	return forms, nil
}

// openTextFile opens path in the Host's text editor.
func (c *SettingsController) openTextFile(signal context.Context, path string) error {
	if c.internals.OpenTextFile != nil {
		return c.internals.OpenTextFile(signal, path)
	}
	return nativecommand.OpenNativeTextFile(signal, path, nativecommand.PathOpenerInternals{})
}

// namespaceView projects one redacted descriptor onto its wire view, field by
// field. Go copies a struct value, so a descriptor cannot carry extra
// properties onto the wire (DSH spells the projection out for the same
// reason); the field set and order are settings.SettingsNamespaceView's.
func namespaceView(descriptor settings.SettingsDescriptor) settings.SettingsNamespaceView {
	return settings.ViewOf(descriptor)
}

// pathOps rewrites wire edits as the settings service's own op type.
func pathOps(ops []pathOpWire) []settings.SettingsPathOp {
	if ops == nil {
		return nil
	}
	converted := make([]settings.SettingsPathOp, len(ops))
	for i, op := range ops {
		converted[i] = settings.SettingsPathOp{Op: op.Op, Path: op.Path, Value: op.Value}
	}
	return converted
}

// revisionOf narrows the wire revision to the service's integer revision.
// DSH compares JS numbers; the wire carries integral revisions, and a
// fractional one still differs from the stored integer, so truncation keeps
// the conflict outcome.
func revisionOf(expected *float64) *int {
	if expected == nil {
		return nil
	}
	revision := int(*expected)
	return &revision
}

// aborted reports whether signal is cancelled.
func aborted(signal context.Context) bool {
	return signal != nil && signal.Err() != nil
}

// messageOf is DSH `messageOf`: an Error's message, or the value's text.
func messageOf(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// rejected classifies one seam refusal.
//
// A stale writer is its own outcome, not a malformed request: the client must
// re-read and re-apply rather than treat the write as invalid. Everything
// else is `settings/rejected` carrying the seam's own message.
func rejected(ns string, err error) error {
	var conflict *settings.SettingsConflictError
	if errors.As(err, &conflict) && conflict.Code() == "SETTINGS_CONFLICT" {
		failure := gateway.NewRemoteError("settings/conflict", messageOf(err), map[string]any{
			"ns":       ns,
			"expected": conflict.Expected,
			"actual":   conflict.Actual,
		})
		failure.Cause = err
		return failure
	}
	failure := gateway.NewRemoteError("settings/rejected", messageOf(err), map[string]any{"ns": ns})
	failure.Cause = err
	return failure
}

// settingsOf resolves the service owning one invocation of this
// package. The Gateway already refused the call when the service is absent.
func settingsOf(inv *gateway.Invocation) *SettingsController {
	return gateway.MustReceiver[*SettingsController](inv)
}

// service is the option every method here carries: the Cordis key checked
// (and resolved) at call time.
var settingsService = gateway.WithService(ServiceName)

// Methods is this package's static Remote surface, declared at package
// load (see packages/api/gateway/static.go).
var settingsMethods = []gateway.Method{
	gateway.Unary(Namespace, "describe", func(inv *gateway.Invocation, _ noArgs) (settings.SettingsDescribeValue, error) {
		return settingsOf(inv).Describe()
	}, settingsService),
	gateway.Unary(Namespace, "update", func(inv *gateway.Invocation, args updateArgs) (settings.SettingsNamespaceView, error) {
		return settingsOf(inv).Update(args.NS, args.Patch, args.ExpectedRevision)
	}, settingsService),
	gateway.Unary(Namespace, "replace", func(inv *gateway.Invocation, args replaceArgs) (settings.SettingsNamespaceView, error) {
		return settingsOf(inv).Replace(args.NS, args.Section, args.ExpectedRevision)
	}, settingsService),
	gateway.Unary(Namespace, "mutate", func(inv *gateway.Invocation, args mutateArgs) (settings.SettingsNamespaceView, error) {
		return settingsOf(inv).Mutate(args.NS, args.Ops, args.ExpectedRevision)
	}, settingsService),
	gateway.Unary(Namespace, "openSettingsDocument", func(inv *gateway.Invocation, _ noArgs) (SettingsDocumentOpenValue, error) {
		return settingsOf(inv).OpenSettingsDocument(inv.Signal)
	}, settingsService, gateway.WithCancellation()),
}

func init() { gateway.Declare(PackageName, settingsMethods...) }
