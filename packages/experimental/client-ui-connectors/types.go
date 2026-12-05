// Port of DSH packages/experimental/client-ui-connectors/src/types.ts: the
// custom MCP server form and list that cross the `connectors` Remote, and its
// Remote failures.

package clientuiconnectors

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// Transport is how the manager reaches the server: `streamable-http` or `stdio`.
type Transport = string

// AuthKind is how a remote server authenticates: `none`, `token`, or `oauth`.
type AuthKind = string

// The Remote failure codes of the `connectors` service (DSH RemoteErrorDetailsMap).
const (
	// CodeConflict: the server rows changed after the caller read them; the
	// caller waits for the next list before the next change. `server` names
	// the server as the change did: the draft's name for a save, the row id
	// for a removal or a switch.
	CodeConflict = "connectors/conflict"
	// CodeRefused: the Host refused one step of a custom server change, which
	// stopped there; the message names the refusal.
	CodeRefused = "connectors/refused"
)

// DraftRow is one header or environment row; a secret row keeps its stored
// reference until a new value replaces it.
type DraftRow struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Secret bool   `json:"secret"`
	// Ref is the stored reference (nil = absent).
	Ref *string `json:"ref,omitempty"`
}

// ServerDraft is every field the form edits.
type ServerDraft struct {
	Name      string     `json:"name"`
	Transport Transport  `json:"transport"`
	URL       string     `json:"url"`
	Headers   []DraftRow `json:"headers"`
	Command   string     `json:"command"`
	Args      []string   `json:"args"`
	Env       []DraftRow `json:"env"`
	Cwd       string     `json:"cwd"`
	Auth      AuthKind   `json:"auth"`
	Token     string     `json:"token"`
	// TokenRef is the stored header token reference (nil = absent).
	TokenRef *string `json:"tokenRef,omitempty"`
	ClientID string  `json:"clientId"`
	Scope    string  `json:"scope"`
}

// DraftProblem is a reason the form refuses to save; each has a
// `problem.<kind>` dictionary entry.
type DraftProblem = string

// The draft problems.
const (
	ProblemNameInvalid         DraftProblem = "name-invalid"
	ProblemNameTaken           DraftProblem = "name-taken"
	ProblemURLInvalid          DraftProblem = "url-invalid"
	ProblemCommandMissing      DraftProblem = "command-missing"
	ProblemTokenMissing        DraftProblem = "token-missing"
	ProblemRowKeyMissing       DraftProblem = "row-key-missing"
	ProblemRowKeyDuplicate     DraftProblem = "row-key-duplicate"
	ProblemRowKeyReserved      DraftProblem = "row-key-reserved"
	ProblemRowSecretMissing    DraftProblem = "row-secret-missing"
	ProblemAuthorizationHeader DraftProblem = "authorization-header"
	ProblemNameOAuth           DraftProblem = "name-oauth"
)

// DraftSecret is one secret value entered in the form and the reference it is
// stored under.
type DraftSecret struct {
	Ref   string `json:"ref"`
	Value string `json:"value"`
}

// DraftEntry is the server row config to write, and the secret values to store
// under the references it uses.
type DraftEntry struct {
	Entry   map[string]any `json:"entry"`
	Secrets []DraftSecret  `json:"secrets"`
}

// The server row states (DSH CustomServerStatus).
const (
	StateOn     = "on"
	StateOff    = "off"
	StateFailed = "failed"
)

// CustomServerView is one MCP server row of the profile's composition, with
// whether it runs: `on` for a row that is switched on and runs, `off` for one
// that is switched off, and `failed`, with the reason, for one that is
// switched on and does not run.
type CustomServerView struct {
	// ID is the row id, which names the row in a change.
	ID string
	// Name is the server name, or the row id when the row's config carries no
	// `serverName` string.
	Name  string
	State string
	// Error is the reason a `failed` row does not run.
	Error string
	// Raw is the row's config, or nil when the form cannot edit it: the config
	// carries no `serverName` string, names a transport the form does not
	// know, or holds a `!!js` expression.
	Raw map[string]any
	// Inherited is whether a layer other than the profile patch adds the row,
	// such as a bundle; such a row can be edited and switched but not removed.
	Inherited bool
}

// MarshalJSON writes DSH's `{ id, name, state, error?, raw?, inherited }`.
func (v CustomServerView) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	field := func(key string, value any) error {
		if buf.Len() > 1 {
			buf.WriteByte(',')
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		k, _ := json.Marshal(key)
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(encoded)
		return nil
	}
	fields := []struct {
		key   string
		value any
		keep  bool
	}{
		{"id", v.ID, true}, {"name", v.Name, true}, {"state", v.State, true},
		{"error", v.Error, v.State == StateFailed}, {"raw", v.Raw, v.Raw != nil}, {"inherited", v.Inherited, true},
	}
	for _, f := range fields {
		if !f.keep {
			continue
		}
		if err := field(f.key, f.value); err != nil {
			return nil, err
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// CustomServersList is the servers the tab lists, or that the profile cannot
// hold custom servers (`{ available: false }`).
type CustomServersList struct {
	Available bool
	// Revision is a digest of the listed rows' ids, configs, and switches,
	// which a change must name.
	Revision string
	Servers  []CustomServerView
}

// MarshalJSON writes `{ available: false }` or `{ available: true, revision, servers }`.
func (l CustomServersList) MarshalJSON() ([]byte, error) {
	if !l.Available {
		return []byte(`{"available":false}`), nil
	}
	servers := l.Servers
	if servers == nil {
		servers = []CustomServerView{}
	}
	return json.Marshal(struct {
		Available bool               `json:"available"`
		Revision  string             `json:"revision"`
		Servers   []CustomServerView `json:"servers"`
	}{true, l.Revision, servers})
}

// draftFields are the ServerDraft keys the Remote codec requires and their
// kinds; `ref` and `tokenRef` may be absent.
var draftFields = []struct{ key, kind string }{
	{"name", "string"}, {"transport", "transport"}, {"url", "string"}, {"headers", "rows"}, {"command", "string"},
	{"args", "strings"}, {"env", "rows"}, {"cwd", "string"}, {"auth", "auth"}, {"token", "string"},
	{"clientId", "string"}, {"scope", "string"},
}

// UnmarshalJSON is the `ServerDraft` codec of the `connectors/saveServer`
// descriptor: every required field present with its type, the transport and
// authentication among their literals; unknown keys are dropped as zod's
// object schema does.
func (d *ServerDraft) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return errors.New("ServerDraft must be an object")
	}
	for _, field := range draftFields {
		value, ok := fields[field.key]
		if !ok {
			return fmt.Errorf("ServerDraft.%s is required", field.key)
		}
		if err := checkKind("ServerDraft."+field.key, field.kind, value); err != nil {
			return err
		}
	}
	if value, ok := fields["tokenRef"]; ok {
		if err := checkKind("ServerDraft.tokenRef", "string", value); err != nil {
			return err
		}
	}
	type plain ServerDraft
	var out plain
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	*d = ServerDraft(out)
	return nil
}

func isNull(value json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(value), []byte("null")) }

// checkKind validates one wire value of the draft.
func checkKind(path, kind string, value json.RawMessage) error {
	switch kind {
	case "string":
		var s string
		if isNull(value) || json.Unmarshal(value, &s) != nil {
			return fmt.Errorf("%s must be a string", path)
		}
	case "boolean":
		var b bool
		if isNull(value) || json.Unmarshal(value, &b) != nil {
			return fmt.Errorf("%s must be a boolean", path)
		}
	case "transport", "auth":
		var s string
		if isNull(value) || json.Unmarshal(value, &s) != nil {
			return fmt.Errorf("%s must be a string", path)
		}
		allowed := map[string][]string{"transport": {"streamable-http", "stdio"}, "auth": {"none", "token", "oauth"}}[kind]
		for _, literal := range allowed {
			if s == literal {
				return nil
			}
		}
		return fmt.Errorf("%s must be one of %q", path, allowed)
	case "strings":
		var items []json.RawMessage
		if isNull(value) || json.Unmarshal(value, &items) != nil {
			return fmt.Errorf("%s must be an array of strings", path)
		}
		for _, item := range items {
			if err := checkKind(path+"[]", "string", item); err != nil {
				return err
			}
		}
	case "rows":
		var items []json.RawMessage
		if isNull(value) || json.Unmarshal(value, &items) != nil {
			return fmt.Errorf("%s must be an array of rows", path)
		}
		for _, item := range items {
			var row map[string]json.RawMessage
			if isNull(item) || json.Unmarshal(item, &row) != nil {
				return fmt.Errorf("%s[] must be an object", path)
			}
			for _, required := range []struct{ key, kind string }{{"key", "string"}, {"value", "string"}, {"secret", "boolean"}} {
				v, ok := row[required.key]
				if !ok {
					return fmt.Errorf("%s[].%s is required", path, required.key)
				}
				if err := checkKind(path+"[]."+required.key, required.kind, v); err != nil {
					return err
				}
			}
			if v, ok := row["ref"]; ok {
				if err := checkKind(path+"[].ref", "string", v); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
