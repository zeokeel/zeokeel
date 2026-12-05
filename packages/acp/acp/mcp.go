// Port of DSH packages/acp/acp/src/mcp.ts.
//
// Standard ACP MCP-server declarations translated into Agent-scoped MCP clients.

package acp

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	cordis "github.com/zeokeel/zeokeel-kernel"
	"golang.org/x/text/unicode/norm"

	mcpclient "github.com/zeokeel/zeokeel/packages/mcp/mcp-client"
)

// validServerName is the ACP server name that needs no normalization.
var validServerName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// AcpMcpConfigError is a caller-correctable MCP declaration failure.
type AcpMcpConfigError struct{ Message string }

// Error implements error.
func (e *AcpMcpConfigError) Error() string { return e.Message }

// MCPServer is one ACP MCP server declaration. A stdio declaration omits Type;
// an HTTP declaration sets Type to `http`.
type MCPServer struct {
	Name    string     `json:"name"`
	Command string     `json:"command,omitempty"`
	Args    []string   `json:"args,omitempty"`
	Env     []ACPEntry `json:"env,omitempty"`
	Type    string     `json:"type,omitempty"`
	URL     string     `json:"url,omitempty"`
	Headers []ACPEntry `json:"headers,omitempty"`
}

// ACPEntry is one ordered ACP name/value entry (an environment variable or an
// HTTP header).
type ACPEntry struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// MountACPMCPServers validates and mounts one session's complete standard MCP
// server list before Agent publication.
func MountACPMCPServers(agentCtx cordis.Context, servers []MCPServer, sessionCwd string) error {
	configs, err := resolveMCPConfigs(servers, sessionCwd)
	if err != nil {
		return err
	}
	for _, config := range configs {
		if _, err := agentCtx.Plugin(&mcpclient.Plugin{}, config); err != nil {
			return err
		}
	}
	return nil
}

// resolveMCPConfigs converts the stable stdio/HTTP ACP transports and rejects
// every other transport.
func resolveMCPConfigs(servers []MCPServer, sessionCwd string) ([]map[string]any, error) {
	names := map[string]bool{}
	configs := make([]map[string]any, 0, len(servers))
	for index, server := range servers {
		serverName, err := normalizeServerName(server.Name)
		if err != nil {
			return nil, err
		}
		if names[serverName] {
			return nil, &AcpMcpConfigError{"mcpServers contains duplicate normalized name: " + serverName}
		}
		names[serverName] = true
		if server.Type == "" {
			if !filepath.IsAbs(server.Command) {
				return nil, &AcpMcpConfigError{
					"mcpServers[" + itoa(index) + "].command must be an absolute path"}
			}
			env, err := entriesToRecord(server.Env, "mcpServers["+itoa(index)+"].env", "environment")
			if err != nil {
				return nil, err
			}
			config, err := validateClientConfig(index, map[string]any{
				"transport":          mcpclient.TransportStdio,
				"serverName":         serverName,
				"command":            server.Command,
				"args":               stringsToAny(server.Args),
				"env":                env,
				"cwd":                sessionCwd,
				"failOnStartupError": true,
			})
			if err != nil {
				return nil, err
			}
			config["env"] = env
			configs = append(configs, config)
			continue
		}
		if server.Type == "http" {
			if err := assertHTTPURL(server.URL, "mcpServers["+itoa(index)+"].url"); err != nil {
				return nil, err
			}
			headers, err := entriesToRecord(server.Headers, "mcpServers["+itoa(index)+"].headers", "header")
			if err != nil {
				return nil, err
			}
			config, err := validateClientConfig(index, map[string]any{
				"transport":          mcpclient.TransportHTTP,
				"serverName":         serverName,
				"url":                server.URL,
				"headers":            headers,
				"failOnStartupError": true,
			})
			if err != nil {
				return nil, err
			}
			config["headers"] = headers
			configs = append(configs, config)
			continue
		}
		return nil, &AcpMcpConfigError{
			"mcpServers[" + itoa(index) + "] transport " + server.Type + " is not supported"}
	}
	return configs, nil
}

// entriesToRecord converts ordered ACP name/value entries without silently
// accepting duplicate keys.
func entriesToRecord(entries []ACPEntry, field, kind string) (map[string]any, error) {
	result := map[string]any{}
	names := map[string]bool{}
	for _, entry := range entries {
		if kind == "header" {
			if !validHeaderName(entry.Name) || !validHeaderValue(entry.Value) {
				return nil, &AcpMcpConfigError{field + " contains an invalid header entry"}
			}
		} else if entry.Name == "" || strings.Contains(entry.Name, "=") ||
			strings.ContainsRune(entry.Name, 0) || strings.ContainsRune(entry.Value, 0) {
			return nil, &AcpMcpConfigError{field + " contains an invalid environment entry"}
		}
		identity := entry.Name
		if kind == "header" {
			identity = strings.ToLower(entry.Name)
		}
		if names[identity] {
			return nil, &AcpMcpConfigError{field + " contains duplicate name: " + entry.Name}
		}
		names[identity] = true
		result[entry.Name] = entry.Value
	}
	return result, nil
}

// validHeaderName mirrors node:http validateHeaderName.
func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for index := 0; index < len(name); index++ {
		character := name[index]
		switch {
		case character >= 'a' && character <= 'z':
		case character >= 'A' && character <= 'Z':
		case character >= '0' && character <= '9':
		case strings.ContainsRune("!#$%&'*+-.^_`|~", rune(character)):
		default:
			return false
		}
	}
	return true
}

// validHeaderValue mirrors node:http validateHeaderValue.
func validHeaderValue(value string) bool {
	for _, character := range value {
		if character == 0 || character == '\n' || character == '\r' {
			return false
		}
	}
	return true
}

// normalizeServerName produces a stable DSH tool namespace from ACP's
// human-readable server name.
func normalizeServerName(name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", &AcpMcpConfigError{"mcpServers contains an invalid server name"}
	}
	for _, character := range name {
		if character < 0x20 || character == 0x7f {
			return "", &AcpMcpConfigError{"mcpServers contains an invalid server name"}
		}
	}
	if validServerName.MatchString(name) {
		return name, nil
	}
	var slug strings.Builder
	for _, character := range norm.NFKD.String(name) {
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') || character == '_' || character == '-' {
			slug.WriteRune(character)
		} else if !unicode.IsSpace(character) {
			slug.WriteByte('_')
		} else {
			slug.WriteByte('_')
		}
	}
	trimmed := strings.Trim(slug.String(), "_")
	if len(trimmed) > 20 {
		trimmed = trimmed[:20]
	}
	if trimmed == "" {
		trimmed = "server"
	}
	digest := sha256.Sum256([]byte(name))
	normalized := trimmed + "_" + hex.EncodeToString(digest[:])[:8]
	if len(normalized) > 32 {
		normalized = normalized[:32]
	}
	return normalized, nil
}

// assertHTTPURL requires the stable Streamable HTTP transport URL schemes.
func assertHTTPURL(value, field string) error {
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return &AcpMcpConfigError{field + " must be an absolute HTTP(S) URL"}
	}
	return nil
}

// validateClientConfig maps the existing MCP provider's schema error into ACP
// invalid params.
func validateClientConfig(index int, config map[string]any) (map[string]any, error) {
	if _, err := mcpclient.ConfigSchema.Validate(config); err != nil {
		return nil, &AcpMcpConfigError{
			"mcpServers[" + itoa(index) + "] is invalid: " + err.Error()}
	}
	return config, nil
}

func stringsToAny(values []string) []any {
	out := make([]any, 0, len(values))
	for _, value := range values {
		out = append(out, value)
	}
	return out
}

// itoa renders a non-negative index.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
