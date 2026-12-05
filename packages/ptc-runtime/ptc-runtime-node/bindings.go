// Port of DSH packages/ptc-runtime/ptc-runtime-node/src/bindings.ts.
//
// Validate and capture the binding names available to one program, and
// invoke a host binding for the child.

package ptcruntimenode

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

// RESERVED_PREFIX is the scoped REPL evaluator's internal identifier prefix
// (DSH src/evaluators/scoped-repl.ts, which runs in the embedded bootstrap).
const RESERVED_PREFIX = "__$binding_"

var identifierPattern = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

func jsonQuote(text string) string { return string(marshalJS(text)) }

func invalidArgument(message string) error {
	return ptcruntime.NewPtcRuntimeError(message, ptcruntime.PTC_RUNTIME_INVALID_ARGUMENT, nil)
}

// bindingSet is the validated namespaces keyed by their declared global, in
// declaration order.
type bindingSet struct {
	order  []string
	byName map[string]ptcruntime.PtcBindingNamespace
}

func (b bindingSet) get(global string) (ptcruntime.PtcBindingNamespace, bool) {
	namespace, ok := b.byName[global]
	return namespace, ok
}

// ValidateBindings rejects unusable namespaces before starting a process.
// programFormat selects evaluator syntax whose internal identifiers must
// remain reserved.
func ValidateBindings(request ptcruntime.PtcRunRequest, programFormat ptcruntime.PtcProgramFormat) (bindingSet, error) {
	bindings := bindingSet{byName: map[string]ptcruntime.PtcBindingNamespace{}}
	for _, namespace := range request.Bindings {
		if !identifierPattern.MatchString(namespace.Global) || ptcruntime.RESERVED_BINDING_WORDS[namespace.Global] ||
			(programFormat == FormatScopedRepl && strings.Contains(namespace.Global, RESERVED_PREFIX)) {
			return bindingSet{}, invalidArgument("dsh-ptc-runtime-node: binding global " + jsonQuote(namespace.Global) + " is not a usable identifier")
		}
		if ptcruntime.RESERVED_BINDING_GLOBALS[namespace.Global] {
			return bindingSet{}, invalidArgument("dsh-ptc-runtime-node: reserved binding global " + jsonQuote(namespace.Global))
		}
		if _, dup := bindings.byName[namespace.Global]; dup {
			return bindingSet{}, invalidArgument("dsh-ptc-runtime-node: duplicate binding global " + jsonQuote(namespace.Global))
		}
		bindings.byName[namespace.Global] = namespace
		bindings.order = append(bindings.order, namespace.Global)
	}
	errorClassNames := map[string]bool{}
	for _, namespace := range request.Bindings {
		descriptor := namespace.ErrorClass
		if descriptor == nil {
			continue
		}
		if !identifierPattern.MatchString(descriptor.Name) || ptcruntime.RESERVED_BINDING_WORDS[descriptor.Name] ||
			(programFormat == FormatScopedRepl && strings.Contains(descriptor.Name, RESERVED_PREFIX)) {
			return bindingSet{}, invalidArgument("dsh-ptc-runtime-node: binding error class " + jsonQuote(descriptor.Name) + " is not a usable identifier")
		}
		if ptcruntime.RESERVED_BINDING_GLOBALS[descriptor.Name] {
			return bindingSet{}, invalidArgument("dsh-ptc-runtime-node: reserved binding global " + jsonQuote(descriptor.Name))
		}
		if _, dup := bindings.byName[descriptor.Name]; dup || errorClassNames[descriptor.Name] {
			return bindingSet{}, invalidArgument("dsh-ptc-runtime-node: duplicate injected global " + jsonQuote(descriptor.Name))
		}
		member := descriptor.MemberNameProperty
		if member == "" || ptcruntime.RESERVED_ERROR_MEMBERS[member] {
			return bindingSet{}, invalidArgument("dsh-ptc-runtime-node: binding error member property " + jsonQuote(member) + " is not usable")
		}
		errorClassNames[descriptor.Name] = true
	}
	return bindings, nil
}

// InvokeBinding invokes a host binding and encodes its lossless result.
// binding is nil when the current evaluation does not declare it; image
// registers host-issued images with the owning process.
func InvokeBinding(ctx context.Context, binding ptcruntime.PtcBindingFunction, args any, image func(*ptcruntime.PtcImage) PtcImageWire) (BindingResult, error) {
	if binding == nil {
		return BindingResult{}, errors.New("binding is unavailable in this evaluation; reacquire the current tool")
	}
	resolved, err := binding(ctx, args)
	if err != nil {
		return BindingResult{}, err
	}
	var inspection *string
	if inspectable, ok := resolved.(*ptcruntime.PtcInspectableValue); ok && inspectable != nil {
		text := inspectable.Text
		inspection = &text
		resolved = inspectable.Value
	}
	isImage := func(value any) bool {
		_, ok := value.(*ptcruntime.PtcImage)
		return ok && image != nil
	}
	value, ok := SnapshotPtcJsonValue(resolved, isImage)
	if !ok {
		return BindingResult{}, errors.New("binding resolution must be lossless JSON")
	}
	wire, err := EncodePtcJsonWire(value, func(candidate any) *PtcImageWire {
		if picture, ok := candidate.(*ptcruntime.PtcImage); ok && image != nil {
			token := image(picture)
			return &token
		}
		return nil
	})
	if err != nil {
		return BindingResult{}, errors.New("binding resolution must be lossless JSON")
	}
	return BindingResult{Value: wire, Inspection: inspection}, nil
}

// decodeBindingArgs decodes the child's flat binding arguments.
func decodeBindingArgs(raw json.RawMessage) (any, bool) {
	return DecodePtcJsonWire(raw, nil)
}
