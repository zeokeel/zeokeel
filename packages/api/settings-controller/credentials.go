// Port of DSH packages/api/settings-controller/src/credentials.ts.
//
// Host owner of the `credentials` Remote namespace: the reference half of
// `ctx.credentials` as a browser configuration page reads and writes it.

package settingscontroller

import (
	"regexp"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

// CredentialsServiceName is the Cordis service name of the credentials Remote
// owner (`ctx.credentialsController`).
const CredentialsServiceName = "credentialsController"

// CredentialsNamespace is the Remote wire namespace this owner serves.
const CredentialsNamespace = "credentials"

// CredentialsKey resolves the credentials Remote owner.
var CredentialsKey = cordis.NewServiceKey[*CredentialsController](CredentialsServiceName)

// MaxDescribeRefs is the fan-out bound on one remote `describe` batch. A
// settings page asks about the references its own rows name, so this is far
// above any real page and still keeps one authenticated request from starting
// unbounded provider work.
const MaxDescribeRefs = 64

// credentialRefPatternSource is the reference grammar (DSH
// `credentialRefSchema`). The validation issue quotes it as zod does.
const credentialRefPatternSource = `^[A-Za-z_][A-Za-z0-9_]*$`

// credentialRefPattern is that grammar compiled.
var credentialRefPattern = regexp.MustCompile(credentialRefPatternSource)

// credentialsServiceAbsent is the actionable diagnostic answered while the
// composition mounts no credential provider (DSH text verbatim).
const credentialsServiceAbsent = "credentials service is absent: this deployment does not mount a credential provider (e.g. @deepseek-ai/dsh-credentials-local) in its composition"

// CredentialsPlugin mounts the `credentials` Remote namespace. DSH reaches it
// through `ctx.plugin(CredentialsController)` from the settings owner; a Go
// plugin is a value, so the settings Plugin mounts this one beside itself.
type CredentialsPlugin struct{}

// Name implements cordis.Plugin.
func (*CredentialsPlugin) Name() string { return "CredentialsController" }

// Activate implements cordis.Plugin. The credentials service is optional: the
// namespace stays registered without a provider so a call answers the
// actionable missing-provider diagnostic.
func (*CredentialsPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	controller := &CredentialsController{ctx: ctx}
	if _, err := ctx.Provide(CredentialsKey, controller); err != nil {
		return err
	}
	_, err := gateway.Register(ctx, credentialsMethods...)
	return err
}

// describeRefsArgs is the wire argument list of `credentials/describe`:
// (refs).
type describeRefsArgs struct {
	Refs []string `remote:"refs"`
}

// setCredentialArgs is the wire argument list of `credentials/set`: (ref,
// value).
type setCredentialArgs struct {
	Ref   string `remote:"ref"`
	Value string `remote:"value"`
}

// unsetCredentialArgs is the wire argument list of `credentials/unset`: (ref).
type unsetCredentialArgs struct {
	Ref string `remote:"ref"`
}

// CredentialsController is the Host service backing the `credentials` Remote
// namespace. It carries every wire obligation the credential seam itself does
// not: the batch fan-out bound, the field-by-field view projection, the
// reference-grammar guard, and the refusal mapping. Full secret values cross in
// one direction only — no method here returns one.
type CredentialsController struct {
	ctx cordis.Context
}

// Describe describes several references for one configuration surface.
// Batched because a settings page describes every reference its rows name at
// once, and one round trip keeps those rows from settling separately.
func (c *CredentialsController) Describe(refs []string) (map[string]credentials.CredentialInfo, error) {
	if issues := describeRefIssues(refs); issues != nil {
		return nil, invalidPayload("credentials.describe", issues...)
	}
	branded := make([]credentials.CredentialRef, len(refs))
	for i, ref := range refs {
		branded[i] = mustCredentialRef(ref)
	}
	provider, err := c.provider()
	if err != nil {
		return nil, err
	}
	described := make(map[string]credentials.CredentialInfo, len(refs))
	for i, ref := range refs {
		info, err := provider.Describe(branded[i])
		if err != nil {
			return nil, err
		}
		// Go copies the struct, which is the field-by-field projection DSH
		// spells out: a foreign provider cannot ride extra properties onto the
		// wire (DSH `projectCredentialInfo`).
		described[ref] = info
	}
	return described, nil
}

// Set stores one value from a configuration surface. The value crosses the
// wire in this direction only: no read path returns it.
func (c *CredentialsController) Set(ref, value string) error {
	// DSH validates one object schema, so a bad reference and an empty value
	// are reported together, in schema order.
	if issues := setRequestIssues(ref, value); issues != nil {
		return invalidPayload("credentials.set", issues...)
	}
	branded := mustCredentialRef(ref)
	provider, err := c.provider()
	if err != nil {
		return err
	}
	return c.write(ref, func() error { return provider.Set(branded, value) })
}

// Unset removes one reference from a configuration surface.
func (c *CredentialsController) Unset(ref string) error {
	if issues := credentialRefIssues("ref", ref); issues != nil {
		return invalidPayload("credentials.unset", issues...)
	}
	branded := mustCredentialRef(ref)
	provider, err := c.provider()
	if err != nil {
		return err
	}
	return c.write(ref, func() error { return provider.Unset(branded) })
}

// provider resolves the optional provider or reports how to supply it.
func (c *CredentialsController) provider() (credentials.CredentialProvider, error) {
	provider, ok := c.ctx.Get(credentials.Key)
	if !ok || provider == nil {
		return nil, gateway.NewRemoteError(gateway.CodeInternal, credentialsServiceAbsent, map[string]any{})
	}
	return provider, nil
}

// write runs one remote write and reports every refusal as
// `credential/rejected` carrying the seam's own message: a provider refusal,
// such as a stored document that no longer parses, is what a settings page
// must show verbatim. Callers brand the reference before entering, so a name
// outside the grammar never reaches this path. The details name only the
// reference, so no failure path can carry the value back out.
func (c *CredentialsController) write(ref string, write func() error) error {
	if err := write(); err != nil {
		failure := gateway.NewRemoteError(CodeCredentialRejected, messageOf(err), map[string]any{"ref": ref})
		failure.Cause = err
		return failure
	}
	return nil
}

// describeRefIssues validates a describe batch's size and every name.
//
// zod applies the array's own bound before the element schema, so an oversized
// batch reports the bound alone rather than one issue per bad element.
func describeRefIssues(refs []string) []map[string]any {
	if len(refs) > MaxDescribeRefs {
		return []map[string]any{tooBigIssue("refs", -1, MaxDescribeRefs)}
	}
	var issues []map[string]any
	for index, ref := range refs {
		if !credentialRefPattern.MatchString(ref) {
			issues = append(issues, invalidFormatIssue("refs", index, invalidRefMessage))
		}
	}
	return issues
}

// setRequestIssues validates the two fields of one credential write (DSH
// `setRequestSchema`): `ref` first, then the non-empty `value`.
func setRequestIssues(ref, value string) []map[string]any {
	var issues []map[string]any
	if !credentialRefPattern.MatchString(ref) {
		issues = append(issues, invalidFormatIssue("ref", -1, invalidRefMessage))
	}
	if value == "" {
		issues = append(issues, tooSmallIssue("value", "string"))
	}
	return issues
}

// credentialRefIssues validates one reference-valued field.
func credentialRefIssues(field, ref string) []map[string]any {
	if credentialRefPattern.MatchString(ref) {
		return nil
	}
	return []map[string]any{invalidFormatIssue(field, -1, invalidRefMessage)}
}

// invalidRefMessage is the zod message for a name outside the grammar.
const invalidRefMessage = "Invalid string: must match pattern /^[A-Za-z_][A-Za-z0-9_]*$/"

// mustCredentialRef brands a reference already proven to match the grammar
// (DSH `credentialRef(ref)`).
func mustCredentialRef(ref string) credentials.CredentialRef {
	branded, err := credentials.NewCredentialRef(ref)
	if err != nil {
		// Unreachable: callers validate the same pattern first.
		panic("settings-controller: credential reference passed its grammar but failed branding: " + err.Error())
	}
	return branded
}

// ensure the seam's own grammar matches the wire grammar this owner enforces;
// a divergence would brand a reference every call site rejects.
func init() {
	for _, sample := range []string{"A", "A_b9", "_x", "DEEPSEEK_API_KEY"} {
		if !credentials.IsCredentialRefName(sample) || !credentialRefPattern.MatchString(sample) {
			panic("settings-controller: credential reference grammars diverge on " + sample)
		}
	}
	for _, sample := range []string{"", "9x", "a-b", "a b"} {
		if credentials.IsCredentialRefName(sample) != credentialRefPattern.MatchString(sample) {
			panic("settings-controller: credential reference grammars diverge on " + sample)
		}
	}
}

// credentialsOf resolves the service owning one invocation of this
// package. The Gateway already refused the call when the service is absent.
func credentialsOf(inv *gateway.Invocation) *CredentialsController {
	return gateway.MustReceiver[*CredentialsController](inv)
}

// service is the option every method here carries: the Cordis key checked
// (and resolved) at call time.
var credentialsService = gateway.WithService(CredentialsServiceName)

// Methods is this package's static Remote surface, declared at package
// load (see packages/api/gateway/static.go).
var credentialsMethods = []gateway.Method{
	gateway.Unary(CredentialsNamespace, "describe", func(inv *gateway.Invocation, args describeRefsArgs) (map[string]credentials.CredentialInfo, error) {
		return credentialsOf(inv).Describe(args.Refs)
	}, credentialsService),
	gateway.Unary(CredentialsNamespace, "set", func(inv *gateway.Invocation, args setCredentialArgs) (gateway.Void, error) {
		return gateway.Void{}, credentialsOf(inv).Set(args.Ref, args.Value)
	}, credentialsService),
	gateway.Unary(CredentialsNamespace, "unset", func(inv *gateway.Invocation, args unsetCredentialArgs) (gateway.Void, error) {
		return gateway.Void{}, credentialsOf(inv).Unset(args.Ref)
	}, credentialsService),
}

func init() { gateway.Declare(PackageName, credentialsMethods...) }
