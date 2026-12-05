// Port of DSH packages/experimental/client-ui-connectors/tests/server-form.client.spec.ts:
// the server form reads a server row's config into a draft, validates it, and
// writes it back with credential references. The module is Host code (the
// `connectors` service saves through it), so every case is ported.

package clientuiconnectors

import (
	"reflect"
	"testing"

	"github.com/zeokeel/zeokeel/third_party/loader"
)

func ref(value string) *string { return &value }

func remoteDraft(change func(*ServerDraft)) ServerDraft {
	draft := EmptyDraft()
	draft.Name, draft.URL = "docs", "https://docs.example/mcp"
	if change != nil {
		change(&draft)
	}
	return draft
}

func localDraft(change func(*ServerDraft)) ServerDraft {
	draft := EmptyDraft()
	draft.Name, draft.Transport, draft.Command = "files", "stdio", "npx"
	if change != nil {
		change(&draft)
	}
	return draft
}

func row(key, value string, secret bool, reference *string) DraftRow {
	return DraftRow{Key: key, Value: value, Secret: secret, Ref: reference}
}

func expectEqual(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
}

func TestDraftFromEntryReadsAHeaderTokenAndTheSecretAndPlainHeaders(t *testing.T) {
	got := DraftFromEntry("docs", map[string]any{
		"serverName": "docs", "transport": "streamable-http", "url": "https://docs.example/mcp",
		"headers": map[string]any{"Authorization": "Bearer ${credential:MCP_DOCS_TOKEN}", "X-Api": "${credential:MCP_DOCS_HEADER_X_API}", "X-Team": "core"},
	})
	want := remoteDraft(func(d *ServerDraft) {
		d.Auth, d.TokenRef = "token", ref("MCP_DOCS_TOKEN")
		d.Headers = []DraftRow{row("X-Api", "", true, ref("MCP_DOCS_HEADER_X_API")), row("X-Team", "core", false, nil)}
	})
	expectEqual(t, got, want)
}

func TestDraftFromEntryReadsOAuthAndKeepsALiteralAuthorizationHeader(t *testing.T) {
	got := DraftFromEntry("docs", map[string]any{"url": "https://docs.example/mcp", "oauth": map[string]any{"credentialKey": "mcp-client/docs", "clientId": "app", "scope": "read"}})
	if got.Transport != "streamable-http" || got.Auth != "oauth" || got.ClientID != "app" || got.Scope != "read" || len(got.Headers) != 0 {
		t.Fatalf("draft = %#v", got)
	}
	got = DraftFromEntry("docs", map[string]any{"url": "https://docs.example/mcp", "headers": map[string]any{"authorization": "Bearer literal"}})
	if got.Auth != "none" || got.TokenRef != nil {
		t.Fatalf("draft = %#v", got)
	}
	expectEqual(t, got.Headers, []DraftRow{row("authorization", "Bearer literal", false, nil)})
}

func TestDraftFromEntryReadsALocalCommandAndIgnoresValuesOfTheWrongType(t *testing.T) {
	got := DraftFromEntry("files", map[string]any{
		"serverName": "files", "transport": "stdio", "command": "npx", "args": []any{"-y", 3.0, "server"}, "cwd": "/srv",
		"env": map[string]any{"TOKEN": "${credential:MCP_FILES_ENV_TOKEN}", "MODE": "ro", "COUNT": 2.0},
	})
	want := localDraft(func(d *ServerDraft) {
		d.Args, d.Cwd = []string{"-y", "", "server"}, "/srv"
		// Go maps carry no insertion order: rows come out sorted by key (PARITY.md).
		d.Env = []DraftRow{row("COUNT", "", false, nil), row("MODE", "ro", false, nil), row("TOKEN", "", true, ref("MCP_FILES_ENV_TOKEN"))}
	})
	expectEqual(t, got, want)
	got = DraftFromEntry("files", map[string]any{"transport": "stdio", "args": "npx", "env": []any{"x"}, "headers": nil})
	if len(got.Args) != 0 || len(got.Env) != 0 || len(got.Headers) != 0 {
		t.Fatalf("draft = %#v", got)
	}
}

func TestValidateDraftAcceptsCompleteRemoteAndLocalDrafts(t *testing.T) {
	expectEqual(t, ValidateDraft(remoteDraft(nil), nil, nil), []DraftProblem{})
	expectEqual(t, ValidateDraft(remoteDraft(func(d *ServerDraft) { d.Auth, d.TokenRef = "token", ref("MCP_DOCS_TOKEN") }), nil, nil), []DraftProblem{})
	expectEqual(t, ValidateDraft(localDraft(func(d *ServerDraft) {
		d.Env = []DraftRow{row("TOKEN", "", true, ref("MCP_FILES_ENV_TOKEN"))}
	}), nil, nil), []DraftProblem{})
}

func TestValidateDraftRefusesInvalidNamesAndNamesThatShareAReference(t *testing.T) {
	named := func(name string) ServerDraft { return remoteDraft(func(d *ServerDraft) { d.Name = name }) }
	expectEqual(t, ValidateDraft(named(""), nil, nil), []DraftProblem{"name-invalid"})
	expectEqual(t, ValidateDraft(named("two words"), nil, nil), []DraftProblem{"name-invalid"})
	expectEqual(t, ValidateDraft(remoteDraft(nil), []string{"docs"}, nil), []DraftProblem{"name-taken"})
	expectEqual(t, ValidateDraft(named("a-b"), []string{"a_b"}, nil), []DraftProblem{"name-taken"})
	expectEqual(t, ValidateDraft(named("Docs"), []string{"docs"}, nil), []DraftProblem{"name-taken"})
}

func TestValidateDraftRefusesRowsWithoutANameDuplicatesAndSecretRowsWithoutAValue(t *testing.T) {
	plain := func(key string) DraftRow { return row(key, "v", false, nil) }
	expectEqual(t, ValidateDraft(remoteDraft(func(d *ServerDraft) { d.Headers = []DraftRow{plain(" ")} }), nil, nil), []DraftProblem{"row-key-missing"})
	expectEqual(t, ValidateDraft(remoteDraft(func(d *ServerDraft) { d.Headers = []DraftRow{plain("X-Key"), plain("x_key")} }), nil, nil), []DraftProblem{"row-key-duplicate"})
	expectEqual(t, ValidateDraft(localDraft(func(d *ServerDraft) { d.Env = []DraftRow{row("TOKEN", "", true, nil)} }), nil, nil), []DraftProblem{"row-secret-missing"})
}

func TestValidateDraftRefusesARowUnderTheExpressionKey(t *testing.T) {
	code := func(key string) DraftRow { return row(key, "process.exit()", false, nil) }
	expectEqual(t, ValidateDraft(remoteDraft(func(d *ServerDraft) { d.Headers = []DraftRow{code("__jsExpr")} }), nil, nil), []DraftProblem{"row-key-reserved"})
	expectEqual(t, ValidateDraft(localDraft(func(d *ServerDraft) { d.Env = []DraftRow{code(" __jsExpr ")} }), nil, nil), []DraftProblem{"row-key-reserved"})
	// A local command's entry carries no headers, and a remote server's no environment.
	expectEqual(t, ValidateDraft(localDraft(func(d *ServerDraft) { d.Headers = []DraftRow{code("__jsExpr")} }), nil, nil), []DraftProblem{})
	expectEqual(t, ValidateDraft(remoteDraft(func(d *ServerDraft) { d.Env = []DraftRow{code("__jsExpr")} }), nil, nil), []DraftProblem{})
}

func TestValidateDraftRefusesSecretRowsAndATokenSharingAReference(t *testing.T) {
	// A renamed secret row keeps its reference, so a new row under the old key would store its value under the same one.
	expectEqual(t, ValidateDraft(remoteDraft(func(d *ServerDraft) {
		d.Headers = []DraftRow{row("Y", "", true, ref("MCP_DOCS_HEADER_X")), row("X", "new", true, nil)}
	}), nil, nil), []DraftProblem{"row-key-duplicate"})
	expectEqual(t, ValidateDraft(remoteDraft(func(d *ServerDraft) {
		d.Auth, d.TokenRef, d.Headers = "token", ref("MCP_DOCS_HEADER_K"), []DraftRow{row("K", "v", true, nil)}
	}), nil, nil), []DraftProblem{"row-key-duplicate"})
	expectEqual(t, ValidateDraft(localDraft(func(d *ServerDraft) {
		d.Env = []DraftRow{row("B", "", true, ref("MCP_FILES_ENV_A")), row("A", "v", false, nil)}
	}), nil, nil), []DraftProblem{})
}

func TestValidateDraftChecksALocalDraftForItsCommandOnly(t *testing.T) {
	expectEqual(t, ValidateDraft(localDraft(func(d *ServerDraft) { d.Command, d.URL, d.Auth = " ", "nope", "token" }), nil, nil), []DraftProblem{"command-missing"})
}

func TestValidateDraftChecksARemoteDraft(t *testing.T) {
	expectEqual(t, ValidateDraft(remoteDraft(func(d *ServerDraft) { d.URL = "ftp://docs.example" }), nil, nil), []DraftProblem{"url-invalid"})
	expectEqual(t, ValidateDraft(remoteDraft(func(d *ServerDraft) { d.URL = "docs.example" }), nil, nil), []DraftProblem{"url-invalid"})
	expectEqual(t, ValidateDraft(remoteDraft(func(d *ServerDraft) { d.Auth = "token" }), nil, nil), []DraftProblem{"token-missing"})
	oauth := func(name string) ServerDraft {
		return remoteDraft(func(d *ServerDraft) { d.Auth, d.Name = "oauth", name })
	}
	expectEqual(t, ValidateDraft(oauth("Docs_1"), nil, nil), []DraftProblem{"name-oauth"})
	expectEqual(t, ValidateDraft(oauth("bad name"), nil, nil), []DraftProblem{"name-invalid"})
	// An entry that names its grant keeps it, so only a grant named after the server limits the name.
	expectEqual(t, ValidateDraft(oauth("Docs_1"), nil, map[string]any{"oauth": map[string]any{"credentialKey": "mcp-client/team-docs"}}), []DraftProblem{})
	expectEqual(t, ValidateDraft(oauth("Docs_1"), nil, map[string]any{"oauth": map[string]any{"clientId": "app"}}), []DraftProblem{"name-oauth"})
	expectEqual(t, ValidateDraft(remoteDraft(func(d *ServerDraft) {
		d.Auth, d.Headers = "oauth", []DraftRow{row("Authorization", "x", false, nil)}
	}), nil, nil), []DraftProblem{"authorization-header"})
	expectEqual(t, ValidateDraft(remoteDraft(func(d *ServerDraft) { d.Headers = []DraftRow{row("Authorization", "x", false, nil)} }), nil, nil), []DraftProblem{})
}

func TestEntryFromDraftWritesALocalCommand(t *testing.T) {
	got := EntryFromDraft(localDraft(func(d *ServerDraft) {
		d.Args, d.Cwd = []string{" -y ", "", " server "}, " /srv "
		d.Env = []DraftRow{row("TOKEN", "s3cret", true, nil), row("OLD", "", true, ref("MCP_FILES_ENV_OLD")), row("MODE", "ro", false, nil)}
	}), map[string]any{"serverName": "files", "transport": "stdio", "url": "https://stale", "timeoutMs": 5.0})
	expectEqual(t, got, DraftEntry{
		Entry: map[string]any{
			"serverName": "files", "timeoutMs": 5.0, "transport": "stdio", "command": "npx", "args": []any{"-y", "server"}, "cwd": "/srv",
			"env": map[string]any{"TOKEN": "${credential:MCP_FILES_ENV_TOKEN}", "OLD": "${credential:MCP_FILES_ENV_OLD}", "MODE": "ro"},
		},
		Secrets: []DraftSecret{{Ref: "MCP_FILES_ENV_TOKEN", Value: "s3cret"}},
	})
	if _, has := EntryFromDraft(localDraft(nil), nil).Entry["cwd"]; has {
		t.Fatal("an empty working directory was written")
	}
}

func TestEntryFromDraftWritesARemoteEntryWithItsHeadersAndToken(t *testing.T) {
	got := EntryFromDraft(remoteDraft(func(d *ServerDraft) {
		d.URL, d.Auth, d.Token, d.Headers = " https://docs.example/mcp ", "token", "t0ken", []DraftRow{row("X-Team", "core", false, nil)}
	}), nil)
	expectEqual(t, got, DraftEntry{
		Entry: map[string]any{
			"serverName": "docs", "transport": "streamable-http", "url": "https://docs.example/mcp",
			"headers": map[string]any{"X-Team": "core", "Authorization": "Bearer ${credential:MCP_DOCS_TOKEN}"},
		},
		Secrets: []DraftSecret{{Ref: "MCP_DOCS_TOKEN", Value: "t0ken"}},
	})
	kept := EntryFromDraft(remoteDraft(func(d *ServerDraft) { d.Auth, d.TokenRef = "token", ref("MCP_DOCS_TOKEN") }), nil)
	expectEqual(t, kept.Entry["headers"], map[string]any{"Authorization": "Bearer ${credential:MCP_DOCS_TOKEN}"})
	expectEqual(t, kept.Secrets, []DraftSecret{})
}

func TestEntryFromDraftWritesOAuthWithOnlyTheFilledClientFields(t *testing.T) {
	expectEqual(t, EntryFromDraft(remoteDraft(func(d *ServerDraft) { d.Auth, d.ClientID, d.Scope = "oauth", " app ", " read " }), nil).Entry["oauth"],
		map[string]any{"credentialKey": "mcp-client/docs", "clientId": "app", "scope": "read"})
	expectEqual(t, EntryFromDraft(remoteDraft(func(d *ServerDraft) { d.Auth = "oauth" }), nil).Entry["oauth"], map[string]any{"credentialKey": "mcp-client/docs"})
	if _, has := EntryFromDraft(remoteDraft(nil), map[string]any{"oauth": map[string]any{"credentialKey": "mcp-client/docs"}}).Entry["oauth"]; has {
		t.Fatal("OAuth was kept for a draft without it")
	}
}

func TestEntryFromDraftKeepsTheGrantAndUneditedOAuthFields(t *testing.T) {
	saved := map[string]any{"oauth": map[string]any{"credentialKey": "mcp-client/team-docs", "clientId": "old", "scope": "all", "requestTimeoutMs": 5000.0}}
	expectEqual(t, EntryFromDraft(remoteDraft(func(d *ServerDraft) { d.Auth, d.ClientID = "oauth", "app" }), saved).Entry["oauth"],
		map[string]any{"credentialKey": "mcp-client/team-docs", "requestTimeoutMs": 5000.0, "clientId": "app"})
	expectEqual(t, EntryFromDraft(remoteDraft(func(d *ServerDraft) { d.Auth = "oauth" }), map[string]any{"oauth": "on"}).Entry["oauth"],
		map[string]any{"credentialKey": "mcp-client/docs"})
}

func TestEntryFromDraftNamesTheServerAndDropsTheSwitch(t *testing.T) {
	expectEqual(t, EntryFromDraft(remoteDraft(nil), map[string]any{"serverName": "stale", "enabled": false, "toolCallTimeoutMs": 9.0}).Entry, map[string]any{
		"serverName": "docs", "toolCallTimeoutMs": 9.0, "transport": "streamable-http", "url": "https://docs.example/mcp", "headers": map[string]any{},
	})
}

func TestNamesCredentialReferencesAndListsTheReferencesAServerOwns(t *testing.T) {
	expectEqual(t, CredentialRef("my-docs", "HEADER_X-Api"), "MCP_MY_DOCS_HEADER_X_API")
	expectEqual(t, OwnedRefs("docs", map[string]any{
		"headers": map[string]any{"Authorization": "Bearer ${credential:MCP_DOCS_TOKEN}", "X-Shared": "${credential:TEAM_TOKEN}", "X-Plain": "v", "X-Count": 1.0},
		"env":     map[string]any{"A": "${credential:MCP_DOCS_ENV_A}"},
	}), []string{"MCP_DOCS_TOKEN", "MCP_DOCS_ENV_A"})
	expectEqual(t, OwnedRefs("docs", map[string]any{}), []string{})
}

func TestListsTheReferencesOfEveryExpandedValueOnce(t *testing.T) {
	expectEqual(t, EntryRefs(map[string]any{
		"url":     "https://docs.example/${credential:MCP_DOCS_PATH}/mcp",
		"headers": map[string]any{"X-Pair": "${credential:TEAM_ID}:${credential:MCP_DOCS_HEADER_X_PAIR}"},
		"command": "${credential:MCP_DOCS_BIN}",
		"args":    []any{"--token", "${credential:MCP_DOCS_ENV_A}", 7.0},
		"env":     map[string]any{"A": "${credential:MCP_DOCS_ENV_A}"},
		"cwd":     "/work/${credential:MCP_DOCS_DIR}",
	}), []string{"MCP_DOCS_PATH", "TEAM_ID", "MCP_DOCS_HEADER_X_PAIR", "MCP_DOCS_BIN", "MCP_DOCS_ENV_A", "MCP_DOCS_DIR"})
}

func TestFindsAnExpressionAtAnyDepthAndNoneInPlainValues(t *testing.T) {
	cases := []struct {
		value any
		want  bool
	}{
		{map[string]any{"serverName": "docs", "url": map[string]any{"__jsExpr": "process.env.DOCS_URL"}}, true},
		{map[string]any{"serverName": "files", "args": []any{"-y", map[string]any{"__jsExpr": "process.env.SERVER"}}}, true},
		{map[string]any{"serverName": "docs", "headers": map[string]any{"X-Team": map[string]any{"nested": []any{map[string]any{"__jsExpr": "1"}}}}}, true},
		{map[string]any{"serverName": "docs", "url": "https://docs.example/mcp", "headers": map[string]any{"X-Team": "core"}, "args": []any{"__jsExpr", 7.0, nil}}, false},
		// The Loader evaluates only a string under the key.
		{map[string]any{"serverName": "docs", "headers": map[string]any{"__jsExpr": 5.0}}, false},
		{nil, false},
		// Go-only: the Loader's parsed `!!js` node.
		{map[string]any{"serverName": "docs", "url": loader.JsExpr{Expr: "process.env.DOCS_URL"}}, true},
	}
	for i, c := range cases {
		if got := HoldsExpression(c.value); got != c.want {
			t.Fatalf("case %d: HoldsExpression = %v", i, got)
		}
	}
}
