// Port of DSH packages/ssh/sandbox-ssh/src/index.ts.
//
// Remote argv wrapper that selects and applies the sandbox on the SSH host:
// each confinement request resolves on the same host as its filesystem and
// subprocess providers.

package sandboxssh

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
	"github.com/zeokeel/zeokeel/packages/ssh/ssh"
)

// Name is the Cordis plugin name (DSH: the SshSandboxProvider class).
const Name = "SshSandboxProvider"

// Connection is the `ctx.ssh` surface this provider uses; *ssh.SshConnection
// implements it (Go seam for DSH's test doubles of the `ssh` service).
type Connection interface {
	Request(ctx context.Context, method string, params any, wait bool) (json.RawMessage, error)
}

// SshSandboxProvider resolves each confinement request remotely.
type SshSandboxProvider struct {
	ssh Connection
}

var _ sandbox.SandboxProvider = (*SshSandboxProvider)(nil)

// NewSshSandboxProvider builds the provider over a connection.
func NewSshSandboxProvider(connection Connection) *SshSandboxProvider {
	return &SshSandboxProvider{ssh: connection}
}

// Confine obtains current backend facts for policy from the remote helper.
// Cancellation is reported as its cause; any other failure (transport,
// remote, malformed facts) is SANDBOX_UNAVAILABLE without fallback.
func (p *SshSandboxProvider) Confine(ctx context.Context, argv []string, policy sandbox.SandboxPolicy) (sandbox.ConfinedArgv, error) {
	if ctx != nil && ctx.Err() != nil {
		return sandbox.ConfinedArgv{}, context.Cause(ctx)
	}
	if argv == nil {
		argv = []string{}
	}
	confined, err := func() (sandbox.ConfinedArgv, error) {
		raw, err := p.ssh.Request(ctx, "sandbox", map[string]any{"argv": argv, "policy": policy}, false)
		if err != nil {
			return sandbox.ConfinedArgv{}, err
		}
		return parseFacts(raw)
	}()
	if ctx != nil && ctx.Err() != nil {
		return sandbox.ConfinedArgv{}, context.Cause(ctx)
	}
	if err != nil {
		return sandbox.ConfinedArgv{}, sandbox.NewSandboxUnavailableError(policy.Mode, err.Error())
	}
	return confined, nil
}

func invalid(format string, args ...any) error {
	return &ssh.ValidationError{Message: fmt.Sprintf(format, args...)}
}

func strictObject(raw json.RawMessage, allowed ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, invalid("Invalid input: expected object")
	}
	for key := range fields {
		if !slices.Contains(allowed, key) {
			return nil, invalid("Unrecognized key: %q", key)
		}
	}
	return fields, nil
}

func stringList(fields map[string]json.RawMessage, key string, optional bool) ([]string, bool, error) {
	raw, ok := fields[key]
	if !ok {
		if optional {
			return nil, false, nil
		}
		return nil, false, invalid("Invalid input: expected array at %s", key)
	}
	var values []json.RawMessage
	if json.Unmarshal(raw, &values) != nil || values == nil {
		return nil, false, invalid("Invalid input: expected array at %s", key)
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		var text string
		if json.Unmarshal(value, &text) != nil || string(value) == "null" {
			return nil, false, invalid("Invalid input: expected string at %s", key)
		}
		out = append(out, text)
	}
	return out, true, nil
}

// parseFacts is the strict `factsSchema`; rule fields absent on the wire
// stay absent.
func parseFacts(raw json.RawMessage) (sandbox.ConfinedArgv, error) {
	fields, err := strictObject(raw, "argv", "enforcement", "denialSignatures", "runnerFailureRules")
	if err != nil {
		return sandbox.ConfinedArgv{}, err
	}
	var facts sandbox.ConfinedArgv
	if facts.Argv, _, err = stringList(fields, "argv", false); err != nil {
		return facts, err
	}
	if len(facts.Argv) < 1 {
		return facts, invalid("Too small: expected array to have >=1 items at argv")
	}
	var enforcement string
	if json.Unmarshal(fields["enforcement"], &enforcement) != nil || (enforcement != sandbox.EnforcementFull && enforcement != sandbox.EnforcementPartial) {
		return facts, invalid("Invalid option at enforcement")
	}
	facts.Enforcement = enforcement
	if facts.DenialSignatures, _, err = stringList(fields, "denialSignatures", false); err != nil {
		return facts, err
	}
	var rules []json.RawMessage
	if json.Unmarshal(fields["runnerFailureRules"], &rules) != nil || rules == nil {
		return facts, invalid("Invalid input: expected array at runnerFailureRules")
	}
	facts.RunnerFailureRules = make([]sandbox.RunnerFailureRule, 0, len(rules))
	for _, rawRule := range rules {
		ruleFields, err := strictObject(rawRule, "allowedExitCodes", "fatalSignatures", "informationalLines")
		if err != nil {
			return facts, err
		}
		var rule sandbox.RunnerFailureRule
		if rawCodes, ok := ruleFields["allowedExitCodes"]; ok {
			var codes []json.RawMessage
			if json.Unmarshal(rawCodes, &codes) != nil || codes == nil {
				return facts, invalid("Invalid input: expected array at allowedExitCodes")
			}
			rule.AllowedExitCodes = make([]int, 0, len(codes))
			for _, rawCode := range codes {
				// DSH's schema is `z.array(z.number().int())`: a `null` member is
				// not a number. Decoding straight into float64 would silently
				// accept `[null]` as `[0]` (AUDIT-2026-12-03 #16).
				var code float64
				if string(rawCode) == "null" || json.Unmarshal(rawCode, &code) != nil {
					return facts, invalid("Invalid input: expected number at allowedExitCodes")
				}
				if code != float64(int64(code)) {
					return facts, invalid("Invalid input: expected int at allowedExitCodes")
				}
				rule.AllowedExitCodes = append(rule.AllowedExitCodes, int(code))
			}
		}
		if rule.FatalSignatures, _, err = stringList(ruleFields, "fatalSignatures", false); err != nil {
			return facts, err
		}
		if rule.InformationalLines, _, err = stringList(ruleFields, "informationalLines", true); err != nil {
			return facts, err
		}
		facts.RunnerFailureRules = append(facts.RunnerFailureRules, rule)
	}
	return facts, nil
}

// Plugin is the Loader row `@deepseek-ai/dsh-sandbox-ssh`: it provides
// `ctx.sandbox`.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return Name }

// Inject is DSH `static inject = ['ssh']`.
func (*Plugin) Inject() []string { return []string{ssh.ServiceName} }

// Activate provides `ctx.sandbox` over the injected connection.
func (*Plugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	connection, err := ctx.Require(ssh.Key)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(sandbox.Key, sandbox.SandboxProvider(NewSshSandboxProvider(connection)))
	return err
}
