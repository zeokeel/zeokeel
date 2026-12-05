// Port of DSH packages/mcp/mcp-client/src/credentials.ts: runtime template
// resolution and secret redaction for one MCP instance.

package mcpclient

import (
	"context"
	"encoding/json"
	"net/url"
	"sort"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	credentials "github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

// templatedFields returns the transport strings that may carry
// `${credential:…}` tokens, as (value, path) pairs.
func templatedFields(config Config) [][2]string {
	if config.Transport == TransportStdio {
		fields := [][2]string{{config.Command, "command"}}
		for index, arg := range config.Args {
			fields = append(fields, [2]string{arg, "args[" + itoa(index) + "]"})
		}
		keys := sortedKeys(config.Env)
		for _, key := range keys {
			fields = append(fields, [2]string{config.Env[key], "env." + key})
		}
		return append(fields, [2]string{config.Cwd, "cwd"})
	}
	fields := [][2]string{{config.URL, "url"}}
	for _, key := range sortedKeys(config.Headers) {
		fields = append(fields, [2]string{config.Headers[key], "headers." + key})
	}
	return fields
}

// McpTemplateBinding resolves raw configuration through the current
// credential provider and redacts every secret the instance sent.
type McpTemplateBinding struct {
	ctx    cordis.Context
	config Config
	// Refs are the enabled credential references from raw configuration,
	// including currently unconfigured ones.
	Refs map[string]bool

	mu      sync.Mutex
	secrets map[string]bool
}

// NewMcpTemplateBinding validates template syntax and probes the provider,
// exactly where DSH's constructor does.
func NewMcpTemplateBinding(ctx cordis.Context, config Config) (*McpTemplateBinding, error) {
	binding := &McpTemplateBinding{ctx: ctx, config: config, Refs: map[string]bool{}, secrets: map[string]bool{}}
	fields := templatedFields(config)
	values := make([]string, 0, len(fields))
	for _, field := range fields {
		values = append(values, field[0])
	}
	if config.ExpandTemplates {
		for _, ref := range values {
			for _, name := range CredentialRefsIn(ref) {
				binding.Refs[name] = true
			}
		}
		for _, value := range values {
			if err := AssertTemplateSyntax(value, "mcp-client("+config.ServerName+")"); err != nil {
				return nil, err
			}
		}
		if len(binding.Refs) > 0 {
			if _, ok := cordis.Get(ctx, credentials.Key); !ok {
				return nil, NewMcpLocalError("MCP credential templates require a credentials provider", CodeCredentialsUnavailable, nil)
			}
		}
	}
	return binding, nil
}

// Remember retains a secret obtained outside template resolution, such as an
// OAuth access token, plus its URL-encoded form.
func (b *McpTemplateBinding) Remember(value string) string {
	if value == "" {
		return value
	}
	b.mu.Lock()
	b.secrets[value] = true
	b.secrets[url.QueryEscape(value)] = true
	b.mu.Unlock()
	return value
}

// Redacting reports whether this instance sends secrets: templates are
// expanded or OAuth is configured.
func (b *McpTemplateBinding) Redacting() bool {
	return b.config.ExpandTemplates || (b.config.Transport == TransportHTTP && b.config.OAuth != nil)
}

// Redact replaces every secret this binding resolved or remembered, including
// earlier rotations.
func (b *McpTemplateBinding) Redact(text string) string {
	b.mu.Lock()
	secrets := make(map[string]bool, len(b.secrets))
	for secret := range b.secrets {
		secrets[secret] = true
	}
	b.mu.Unlock()
	return RedactSecrets(text, secrets)
}

// Diagnostic formats a failure, naming the operation and redacting secrets
// when templates or OAuth are enabled.
func (b *McpTemplateBinding) Diagnostic(err error, operation string) string {
	if !b.Redacting() {
		return DescribeError(err)
	}
	return "mcp-client(" + b.config.ServerName + "): " + operation + ": " + b.Redact(DescribeError(err))
}

// Resolve resolves transport strings without changing the plugin's raw
// configuration.
func (b *McpTemplateBinding) Resolve(ctx context.Context) (Config, error) {
	if err := ctx.Err(); err != nil {
		return Config{}, err
	}
	if !b.config.ExpandTemplates {
		return b.config.clone(), nil
	}
	needsCredentials := false
	for _, field := range templatedFields(b.config) {
		if hasTemplateToken(field[0]) {
			needsCredentials = true
			break
		}
	}
	if !needsCredentials {
		// A configuration without tokens resolves to itself even when no
		// credentials provider is mounted (DSH resolves token-by-token).
		return b.config.clone(), nil
	}
	provider, ok := cordis.Get(b.ctx, credentials.Key)
	if !ok {
		return Config{}, NewMcpLocalError("MCP credential templates require a credentials provider", CodeCredentialsUnavailable, nil)
	}
	cache := map[string]string{}
	credential := func(ref string) (string, bool) {
		if value, hit := cache[ref]; hit {
			return value, value != ""
		}
		resolved, err := provider.Resolve(credentials.CredentialRef(ref))
		if err != nil || resolved == nil {
			return "", false
		}
		b.Remember(resolved.Value)
		cache[ref] = resolved.Value
		return resolved.Value, true
	}
	resolve := func(value, path string) (string, error) {
		out, err := ResolveTemplateString(value, path, credential)
		if err != nil {
			return "", err
		}
		return out, ctx.Err()
	}
	config := b.config.clone()
	if config.Transport == TransportStdio {
		command, err := resolve(config.Command, "command")
		if err != nil {
			return Config{}, err
		}
		args := make([]string, len(config.Args))
		for index, arg := range config.Args {
			resolved, err := resolve(arg, "args["+itoa(index)+"]")
			if err != nil {
				return Config{}, err
			}
			args[index] = resolved
		}
		env := map[string]string{}
		for _, key := range sortedKeys(config.Env) {
			resolved, err := resolve(config.Env[key], "env."+key)
			if err != nil {
				return Config{}, err
			}
			env[key] = resolved
		}
		cwd, err := resolve(config.Cwd, "cwd")
		if err != nil {
			return Config{}, err
		}
		config.Command, config.Args, config.Env, config.Cwd = command, args, env, cwd
		return config, nil
	}
	endpoint, err := resolve(config.URL, "url")
	if err != nil {
		return Config{}, err
	}
	headers := map[string]string{}
	for _, key := range sortedKeys(config.Headers) {
		resolved, err := resolve(config.Headers[key], "headers."+key)
		if err != nil {
			return Config{}, err
		}
		headers[key] = resolved
	}
	config.URL, config.Headers = endpoint, headers
	return config, nil
}

// bindingValue is the change-detection snapshot of one resolved binding
// (config plus grant identity).
type bindingValue struct {
	config  Config
	grantID string
}

// Equal compares two binding snapshots the way DSH's deepEqualJson does.
func (v bindingValue) Equal(other bindingValue) bool {
	if v.grantID != other.grantID {
		return false
	}
	left, err := json.Marshal(v.config)
	if err != nil {
		return false
	}
	right, err := json.Marshal(other.config)
	if err != nil {
		return false
	}
	return string(left) == string(right)
}

// hasTemplateToken reports whether one configured string names a credential.
func hasTemplateToken(value string) bool { return len(CredentialRefsIn(value)) > 0 }

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
