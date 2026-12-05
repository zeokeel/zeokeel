// Port of DSH packages/experimental/client-ui-connectors/src/server-form.ts: the
// server form's draft, and its conversion from and to an entry, a server row's
// config, with credential references.

package clientuiconnectors

import (
	"regexp"
	"slices"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
	pluginmarketindex "github.com/zeokeel/zeokeel/packages/util/plugin-market-index"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

var (
	serverName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	// The OAuth grant's credential key `mcp-client/<name>` accepts only this segment form.
	oauthName       = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	secretValue     = regexp.MustCompile(`^\$\{credential:([A-Za-z_][A-Za-z0-9_]*)\}$`)
	bearerValue     = regexp.MustCompile(`^Bearer \$\{credential:([A-Za-z_][A-Za-z0-9_]*)\}$`)
	credentialToken = regexp.MustCompile(`\$\{credential:([A-Za-z_][A-Za-z0-9_]*)\}`)
	notRefChar      = regexp.MustCompile(`[^A-Z0-9_]`)
)

// expressionKey is the key the Loader evaluates a map that carries it as a `!!js` expression.
const expressionKey = "__jsExpr"

// formFields are the fields a save writes again, except `enabled`, which a
// server row refuses and a save therefore drops.
var formFields = []string{"serverName", "transport", "url", "headers", "command", "args", "env", "cwd", "enabled", "oauth"}

// oauthFormFields are the `oauth` fields a save writes again; it keeps the
// others, such as the credential key of the grant.
var oauthFormFields = []string{"clientId", "scope"}

// EmptyDraft is the draft of a new server: a remote server without authentication.
func EmptyDraft() ServerDraft {
	return ServerDraft{
		Transport: "streamable-http", Headers: []DraftRow{}, Args: []string{}, Env: []DraftRow{}, Auth: "none",
	}
}

// CredentialRef names the credential reference of one field; names that differ
// only in case, `-`, or `_` map to the same reference.
func CredentialRef(server, field string) string {
	return notRefChar.ReplaceAllString(strings.ToUpper("MCP_"+server+"_"+field), "_")
}

func text(value any) string {
	s, _ := value.(string)
	return s
}

// record is the value when it is a map, else an empty map. A nested config
// object read from a YAML/JSON file is an ordered session-format object (D12);
// it reads like a plain Go map here.
func record(value any) map[string]any {
	if m, ok := sf.Members(value); ok {
		return m
	}
	if m, ok := value.(loader.EntryOptions); ok && m != nil {
		return m
	}
	return map[string]any{}
}

// unedited is the fields of a saved map that a save keeps as they are.
func unedited(saved map[string]any, edited []string) map[string]any {
	out := map[string]any{}
	for key, value := range saved {
		if !slices.Contains(edited, key) {
			out[key] = value
		}
	}
	return out
}

// HoldsExpression tells whether a value holds a `!!js` expression, which the
// Loader evaluates when the server row starts: a map with a string under
// `__jsExpr` (or a parsed loader expression node), at any depth.
func HoldsExpression(value any) bool {
	if loader.IsJsExpr(value) {
		return true
	}
	if items, ok := value.([]any); ok {
		return slices.ContainsFunc(items, HoldsExpression)
	}
	fields := record(value)
	if _, ok := fields[expressionKey].(string); ok {
		return true
	}
	for _, item := range fields {
		if HoldsExpression(item) {
			return true
		}
	}
	return false
}

// keyed is a map's entries in key order. Go maps carry no insertion order, so
// rows read from an entry come out sorted by key (PARITY.md).
func keyed(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func rows(values map[string]any) []DraftRow {
	out := []DraftRow{}
	for _, key := range keyed(values) {
		value := text(values[key])
		if secret := secretValue.FindStringSubmatch(value); secret != nil {
			ref := secret[1]
			out = append(out, DraftRow{Key: key, Value: "", Secret: true, Ref: &ref})
		} else {
			out = append(out, DraftRow{Key: key, Value: value})
		}
	}
	return out
}

// DraftFromEntry reads an entry into a draft; an `Authorization: Bearer
// ${credential:REF}` header becomes the header token. Secret rows keep their
// references and empty values.
func DraftFromEntry(name string, raw map[string]any) ServerDraft {
	headers := record(raw["headers"])
	authorization, found := "", false
	for _, key := range keyed(headers) {
		if strings.ToLower(key) == "authorization" {
			authorization, found = key, true
			break
		}
	}
	var bearer []string
	if found {
		bearer = bearerValue.FindStringSubmatch(text(headers[authorization]))
	}
	oauth := record(raw["oauth"])
	other := map[string]any{}
	for key, value := range headers {
		if bearer == nil || key != authorization {
			other[key] = value
		}
	}
	draft := EmptyDraft()
	draft.Name = name
	if raw["transport"] == "stdio" {
		draft.Transport = "stdio"
	}
	draft.URL = text(raw["url"])
	draft.Headers = rows(other)
	draft.Command = text(raw["command"])
	if args, ok := raw["args"].([]any); ok {
		for _, arg := range args {
			draft.Args = append(draft.Args, text(arg))
		}
	}
	draft.Env = rows(record(raw["env"]))
	draft.Cwd = text(raw["cwd"])
	_, hasOAuth := raw["oauth"]
	switch {
	case bearer != nil:
		draft.Auth = "token"
		ref := bearer[1]
		draft.TokenRef = &ref
	case hasOAuth:
		draft.Auth = "oauth"
	}
	draft.ClientID = text(oauth["clientId"])
	draft.Scope = text(oauth["scope"])
	return draft
}

// httpURL is `URL.canParse(url) && ['http:', 'https:'].includes(new URL(url).protocol)`.
func httpURL(value string) bool {
	protocol, ok := pluginmarketindex.URLProtocol(value)
	return ok && (protocol == "http:" || protocol == "https:")
}

// ValidateDraft lists why a draft cannot be saved, empty when it can; taken
// are the names of the other servers and raw the previous entry, if any.
func ValidateDraft(draft ServerDraft, taken []string, raw map[string]any) []DraftProblem {
	problems := []DraftProblem{}
	if !serverName.MatchString(draft.Name) {
		problems = append(problems, ProblemNameInvalid)
	} else if slices.ContainsFunc(taken, func(other string) bool { return CredentialRef(other, "") == CredentialRef(draft.Name, "") }) {
		// Names and keys that differ only in case, `-`, or `_` would share a credential reference.
		problems = append(problems, ProblemNameTaken)
	}
	rowsOf := draft.Headers
	prefix := "HEADER"
	if draft.Transport == "stdio" {
		rowsOf, prefix = draft.Env, "ENV"
	}
	if slices.ContainsFunc(rowsOf, func(row DraftRow) bool { return trimJS(row.Key) == "" }) {
		problems = append(problems, ProblemRowKeyMissing)
	}
	// The Loader would run the row's value as code when the server row starts.
	if slices.ContainsFunc(rowsOf, func(row DraftRow) bool { return trimJS(row.Key) == expressionKey }) {
		problems = append(problems, ProblemRowKeyReserved)
	}
	// Keys that would map to one reference, and secret rows that would store
	// their values under one reference, since a renamed secret row keeps the
	// reference its key no longer names; a bearer token is stored under one too.
	refs := []string{}
	for _, row := range rowsOf {
		if row.Secret {
			refs = append(refs, rowRef(draft.Name, prefix, row))
		}
	}
	if draft.Transport != "stdio" && draft.Auth == "token" {
		if draft.TokenRef != nil {
			refs = append(refs, *draft.TokenRef)
		} else {
			refs = append(refs, CredentialRef(draft.Name, "TOKEN"))
		}
	}
	keys := map[string]bool{}
	for _, row := range rowsOf {
		keys[CredentialRef("", trimJS(row.Key))] = true
	}
	if len(keys) != len(rowsOf) || len(unique(refs)) != len(refs) {
		problems = append(problems, ProblemRowKeyDuplicate)
	}
	if slices.ContainsFunc(rowsOf, func(row DraftRow) bool { return row.Secret && row.Value == "" && row.Ref == nil }) {
		problems = append(problems, ProblemRowSecretMissing)
	}
	if draft.Transport == "stdio" {
		if trimJS(draft.Command) == "" {
			problems = append(problems, ProblemCommandMissing)
		}
		return problems
	}
	if !httpURL(draft.URL) {
		problems = append(problems, ProblemURLInvalid)
	}
	if draft.Auth == "token" && draft.Token == "" && draft.TokenRef == nil {
		problems = append(problems, ProblemTokenMissing)
	}
	// The name forms the credential key of the grant unless the previous entry
	// names one, which the save keeps.
	_, namesGrant := record(raw["oauth"])["credentialKey"]
	if draft.Auth == "oauth" && !namesGrant && serverName.MatchString(draft.Name) && !oauthName.MatchString(draft.Name) {
		problems = append(problems, ProblemNameOAuth)
	}
	if draft.Auth != "none" && slices.ContainsFunc(draft.Headers, func(row DraftRow) bool { return strings.ToLower(trimJS(row.Key)) == "authorization" }) {
		problems = append(problems, ProblemAuthorizationHeader)
	}
	return problems
}

// trimJS is JavaScript's `String.prototype.trim` (whitespace and line terminators).
func trimJS(value string) string {
	return strings.TrimFunc(value, func(r rune) bool {
		switch r {
		case '\t', '\n', '\v', '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
			return true
		}
		return r >= 0x2000 && r <= 0x200A
	})
}

func unique(values []string) map[string]bool {
	out := map[string]bool{}
	for _, value := range values {
		out[value] = true
	}
	return out
}

// rowRef is the reference a secret row stores its value under: the one it
// keeps, or a new one named after the server and key.
func rowRef(name, prefix string, row DraftRow) string {
	if row.Ref != nil {
		return *row.Ref
	}
	return CredentialRef(name, prefix+"_"+trimJS(row.Key))
}

func rowValues(name, prefix string, draftRows []DraftRow, secrets *[]DraftSecret) map[string]any {
	out := map[string]any{}
	for _, row := range draftRows {
		key := trimJS(row.Key)
		if !row.Secret {
			out[key] = row.Value
			continue
		}
		ref := rowRef(name, prefix, row)
		if row.Value != "" {
			*secrets = append(*secrets, DraftSecret{Ref: ref, Value: row.Value})
		}
		out[key] = "${credential:" + ref + "}"
	}
	return out
}

// EntryFromDraft writes a draft as an entry, keeping the fields of the
// previous entry that the form does not edit. An OAuth entry keeps the `oauth`
// fields of the previous entry other than the client ID and scope, and names
// its grant `mcp-client/<name>` when the previous entry names none. The entry
// names the server in `serverName`; the secrets are the values entered in the form.
func EntryFromDraft(draft ServerDraft, raw map[string]any) DraftEntry {
	entry := unedited(raw, formFields)
	entry["serverName"] = draft.Name
	secrets := []DraftSecret{}
	if draft.Transport == "stdio" {
		args := []any{}
		for _, arg := range draft.Args {
			if trimmed := trimJS(arg); trimmed != "" {
				args = append(args, trimmed)
			}
		}
		entry["transport"] = "stdio"
		entry["command"] = trimJS(draft.Command)
		entry["args"] = args
		entry["env"] = rowValues(draft.Name, "ENV", draft.Env, &secrets)
		if cwd := trimJS(draft.Cwd); cwd != "" {
			entry["cwd"] = cwd
		}
		return DraftEntry{Entry: entry, Secrets: secrets}
	}
	headers := rowValues(draft.Name, "HEADER", draft.Headers, &secrets)
	if draft.Auth == "token" {
		ref := CredentialRef(draft.Name, "TOKEN")
		if draft.TokenRef != nil {
			ref = *draft.TokenRef
		}
		if draft.Token != "" {
			secrets = append(secrets, DraftSecret{Ref: ref, Value: draft.Token})
		}
		headers["Authorization"] = "Bearer ${credential:" + ref + "}"
	}
	entry["transport"] = "streamable-http"
	entry["url"] = trimJS(draft.URL)
	entry["headers"] = headers
	if draft.Auth != "oauth" {
		return DraftEntry{Entry: entry, Secrets: secrets}
	}
	oauth := map[string]any{"credentialKey": "mcp-client/" + draft.Name}
	for key, value := range unedited(record(raw["oauth"]), oauthFormFields) {
		oauth[key] = value
	}
	if clientID := trimJS(draft.ClientID); clientID != "" {
		oauth["clientId"] = clientID
	}
	if scope := trimJS(draft.Scope); scope != "" {
		oauth["scope"] = scope
	}
	entry["oauth"] = oauth
	return DraftEntry{Entry: entry, Secrets: secrets}
}

// EntryRefs lists the credential references an entry uses in the values the
// MCP manager expands: the URL, each header value, the command, each
// argument, each environment value, and the working directory, with every
// reference of a value, each once in first-use order.
func EntryRefs(raw map[string]any) []string {
	headers := record(raw["headers"])
	env := record(raw["env"])
	values := []any{raw["url"]}
	for _, key := range keyed(headers) {
		values = append(values, headers[key])
	}
	values = append(values, raw["command"])
	if args, ok := raw["args"].([]any); ok {
		values = append(values, args...)
	}
	for _, key := range keyed(env) {
		values = append(values, env[key])
	}
	values = append(values, raw["cwd"])
	out := []string{}
	seen := map[string]bool{}
	for _, value := range values {
		for _, match := range credentialToken.FindAllStringSubmatch(text(value), -1) {
			if !seen[match[1]] {
				seen[match[1]] = true
				out = append(out, match[1])
			}
		}
	}
	return out
}

// OwnedRefs lists the credential references a server's entry uses under the
// server's own prefix.
func OwnedRefs(name string, raw map[string]any) []string {
	prefix := CredentialRef(name, "")
	out := []string{}
	for _, ref := range EntryRefs(raw) {
		if strings.HasPrefix(ref, prefix) {
			out = append(out, ref)
		}
	}
	return out
}
