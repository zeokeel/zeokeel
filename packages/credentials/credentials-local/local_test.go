// Port of DSH packages/credentials/credentials-local/tests/local.spec.ts.

package credentialslocal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	launchenvironment "github.com/zeokeel/zeokeel/packages/util/launch-environment"
)

var (
	testKey   = mustRef("DSH_CRED_TEST")
	otherKey  = mustRef("DSH_CRED_OTHER")
	fileInfo6 = credentials.CredentialInfo{Configured: true, Source: "file", Writable: true, Masked: strings.Repeat("•", 6)}
)

// describe('resolveSpec')

func TestResolveSpecDefaultsToCredentialsYamlUnderTheHarnessHomeWithWatchingOn(t *testing.T) {
	spec := ResolveSpec(Config{DshHome: "/custom/home"})
	if spec != (ResolvedSpec{Filename: "/custom/home/.credentials.yaml", Watch: true, DebounceMs: 100}) {
		t.Fatalf("%+v", spec)
	}
}

func TestResolveSpecLetsAnExplicitPathWinOverTheHome(t *testing.T) {
	spec := ResolveSpec(Config{Path: "/etc/dsh/creds.yaml", DshHome: "/ignored", Watch: boolp(false), DebounceMs: floatp(5)})
	if spec != (ResolvedSpec{Filename: "/etc/dsh/creds.yaml", Watch: false, DebounceMs: 5}) {
		t.Fatalf("%+v", spec)
	}
}

func TestParseConfigAcceptsTheLoaderMapping(t *testing.T) {
	config, err := ParseConfig(map[string]any{"path": "/x/.credentials.yaml", "watch": false, "debounceMs": 5})
	if err != nil || config.Path != "/x/.credentials.yaml" || config.Watch == nil || *config.Watch || *config.DebounceMs != 5 {
		t.Fatalf("%+v %v", config, err)
	}
	if _, err := ParseConfig(map[string]any{"debounceMs": -1}); err == nil {
		t.Fatal("negative debounceMs should be rejected")
	}
	if config, err := ParseConfig(nil); err != nil || config != (Config{}) {
		t.Fatalf("%+v %v", config, err)
	}
}

// describe('layering and reads')

func TestDescribesOnlyTheMaskedPreview(t *testing.T) {
	dot := func(n int) string { return strings.Repeat("•", n) }
	smile := func(n int) string { return strings.Repeat("😀", n) }
	cases := [][2]string{
		{"plain", dot(5)},
		{"abcdefghijklmnop", dot(16)},
		{"abcdefghijklmnopq", "abcde" + dot(8) + "nopq"},
		{"sk-abcdefghijklmn", dot(17)},
		{"sk-abcdefghijklmnop", dot(19)},
		{"sk-abcdefghijklmnopq", "sk-abcde" + dot(8) + "nopq"},
		{"vendor_abcdefghijklmnopq", "vendor_abcde" + dot(8) + "nopq"},
		{"sk-proj-abcdefghijklmnopq", "sk-proj-" + dot(13) + "nopq"},
		{"abc-def_abcdefghijklmnopq", "abc-def_a" + dot(12) + "nopq"},
		{"abcdefghijklmnop-", dot(17)},
		{smile(16), dot(16)},
		{smile(17), smile(5) + dot(8) + smile(4)},
		{"sk-" + smile(17), "sk-" + smile(5) + dot(8) + smile(4)},
		{"😀_abcdefghijklmno😀😀", "😀_abcde" + dot(8) + "no😀😀"},
	}
	for _, c := range cases {
		value, masked := c[0], c[1]
		b := boot(t, noWatch(tempPath(t)))
		if err := b.service.Set(testKey, value); err != nil {
			t.Fatal(err)
		}
		expectDescribe(t, b.service, testKey, credentials.CredentialInfo{Configured: true, Source: "file", Writable: true, Masked: masked})
		if len([]rune(masked)) != len([]rune(value)) {
			t.Fatalf("%q: masked length differs", value)
		}
		info, _ := b.service.Describe(testKey)
		encoded, _ := json.Marshal(info)
		if strings.Contains(string(encoded), value) {
			t.Fatalf("%q leaked into %s", value, encoded)
		}
		expectResolved(t, b.service, testKey, value, "file")
	}
}

func TestTreatsAnAbsentFileAsAnEmptyWritableStore(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	expectUnresolved(t, b.service, testKey)
	expectDescribe(t, b.service, testKey, credentials.CredentialInfo{Configured: false, Writable: true})
}

func TestServesFileEntriesAlongsideCommentsAndQuotedValues(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  # notes\n  DSH_CRED_TEST: plain\n  DSH_CRED_OTHER: \"with space\"\n")
	b := boot(t, noWatch(path))
	expectResolved(t, b.service, testKey, "plain", "file")
	expectResolved(t, b.service, otherKey, "with space", "file")
	expectDescribe(t, b.service, testKey, credentials.CredentialInfo{Configured: true, Source: "file", Writable: true, Masked: strings.Repeat("•", 5)})
}

func TestLetsTheManagedFileWinOverANonEmptyProcessEnvironment(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_TEST: from-file\n")
	b := boot(t, noWatch(path))
	t.Setenv("DSH_CRED_TEST", "from-env")
	expectResolved(t, b.service, testKey, "from-file", "file")
	expectDescribe(t, b.service, testKey, credentials.CredentialInfo{Configured: true, Source: "file", Writable: true, Masked: strings.Repeat("•", 9)})
}

func TestTreatsAnEmptyEnvironmentValueAsAbsentFallingThroughToTheFile(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_TEST: stored\n")
	b := boot(t, noWatch(path))
	t.Setenv("DSH_CRED_TEST", "")
	expectResolved(t, b.service, testKey, "stored", "file")
	expectDescribe(t, b.service, testKey, fileInfo6)
}

func TestFailsBootLoudWhenTheDocumentExistsButCannotBeRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "occupied")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	expectBootError(t, noWatch(path), ".")
}

// describe('layer ladder')

func TestLetsTheStoredValueBeatTheUserEnv(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_TEST: stored\n")
	b := bootLayered(t, path, []launchenvironment.LaunchEnvironmentLayerInput{
		{Source: launchenvironment.SourceProcess, Values: map[string]string{}},
		{Source: launchenvironment.SourceUserEnv, Path: "/home/.dsh/.env", Values: map[string]string{"DSH_CRED_TEST": "older-user-env"}},
	})
	expectResolved(t, b.service, testKey, "stored", "file")
	expectDescribe(t, b.service, testKey, fileInfo6)
	if err := b.service.Set(testKey, "rotated"); err != nil {
		t.Fatal(err)
	}
	expectResolved(t, b.service, testKey, "rotated", "file")
}

func TestStoresOverALaunchEnvironmentValueAndRevealsItAgainAfterUnset(t *testing.T) {
	b := bootLayered(t, tempPath(t), []launchenvironment.LaunchEnvironmentLayerInput{
		{Source: launchenvironment.SourceProcess, Values: map[string]string{"DSH_CRED_TEST": "from-launch"}},
	})
	envInfo := credentials.CredentialInfo{Configured: true, Source: "env", Writable: true}
	expectResolved(t, b.service, testKey, "from-launch", "env")
	expectDescribe(t, b.service, testKey, envInfo)
	if err := b.service.Set(testKey, "stored"); err != nil {
		t.Fatal(err)
	}
	expectResolved(t, b.service, testKey, "stored", "file")
	expectDescribe(t, b.service, testKey, fileInfo6)
	if err := b.service.Unset(testKey); err != nil {
		t.Fatal(err)
	}
	expectResolved(t, b.service, testKey, "from-launch", "env")
	expectDescribe(t, b.service, testKey, envInfo)
}

func TestServesTheUserEnvOnlyWhenNothingIsStored(t *testing.T) {
	b := bootLayered(t, tempPath(t), []launchenvironment.LaunchEnvironmentLayerInput{
		{Source: launchenvironment.SourceProcess, Values: map[string]string{}},
		{Source: launchenvironment.SourceUserEnv, Path: "/home/.dsh/.env", Values: map[string]string{"DSH_CRED_TEST": "from-user-env"}},
	})
	expectResolved(t, b.service, testKey, "from-user-env", "user-env")
	expectDescribe(t, b.service, testKey, credentials.CredentialInfo{Configured: true, Source: "user-env", Writable: true})
}

func TestServesTheInvokingProjectEnvOverTheUserOneButNeverOverTheStore(t *testing.T) {
	path := tempPath(t)
	layers := []launchenvironment.LaunchEnvironmentLayerInput{
		{Source: launchenvironment.SourceProcess, Values: map[string]string{}},
		{Source: launchenvironment.SourceProjectEnv, Path: "/work/.env", Values: map[string]string{"DSH_CRED_TEST": "from-project"}},
		{Source: launchenvironment.SourceUserEnv, Path: "/home/.dsh/.env", Values: map[string]string{"DSH_CRED_TEST": "from-user"}},
	}
	bare := bootLayered(t, path, layers)
	expectResolved(t, bare.service, testKey, "from-project", "project-env")
	expectDescribe(t, bare.service, testKey, credentials.CredentialInfo{Configured: true, Source: "project-env", Writable: true})

	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_TEST: stored\n")
	stored := bootLayered(t, path, layers)
	expectResolved(t, stored.service, testKey, "stored", "file")
}

func TestRefusesADocumentOtherOSUsersCanRead(t *testing.T) {
	path := tempPath(t)
	if err := os.WriteFile(path, []byte("version: 1\nrefs:\n  DSH_CRED_TEST: leaked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	expectBootError(t, noWatch(path), `readable beyond its owner \(mode 644\)`)
}

func TestPropagatesAPermissionCheckThatFailsForAReasonOtherThanAbsence(t *testing.T) {
	notADirectory := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(notADirectory, []byte("a regular file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The kernel reports the activation failure as text; ENOTDIR's.
	expectBootError(t, noWatch(filepath.Join(notADirectory, ".credentials.yaml")), syscall.ENOTDIR.Error())
}

func TestPropagatesAPermissionCheckRejectedBeforeTheOSLookup(t *testing.T) {
	expectBootError(t, noWatch(filepath.Join(t.TempDir(), ".credentials\x00.yaml")), "invalid argument")
}

func TestPropagatesAReadThatFailsForAReasonOtherThanAbsence(t *testing.T) {
	path := tempPath(t)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	expectBootError(t, noWatch(path), syscall.EISDIR.Error())
}

func TestKeepsTheManagedStoreWritableWhenTheInheritedEnvironmentAlsoNamesIt(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_TEST: stored\n")
	b := bootLayered(t, path, []launchenvironment.LaunchEnvironmentLayerInput{
		{Source: launchenvironment.SourceProcess, Values: map[string]string{"DSH_CRED_TEST": "from-shell"}},
		{Source: launchenvironment.SourceUserEnv, Path: "/home/.dsh/.env", Values: map[string]string{"DSH_CRED_TEST": "from-user-env"}},
	})
	expectResolved(t, b.service, testKey, "stored", "file")
	expectDescribe(t, b.service, testKey, fileInfo6)
	if err := b.service.Set(testKey, "next"); err != nil {
		t.Fatal(err)
	}
	expectResolved(t, b.service, testKey, "next", "file")
	expectDescribe(t, b.service, testKey, credentials.CredentialInfo{Configured: true, Source: "file", Writable: true, Masked: strings.Repeat("•", 4)})
}

// describe('document validation')

func TestFailsBootOnInvalidDocuments(t *testing.T) {
	cases := []struct{ name, text, pattern string }{
		{"a non-mapping root", "just a string\n", `must be a mapping`},
		{"a sequence root", "- DSH_CRED_TEST\n", `must be a mapping`},
		{"the flat layout with a non-string value", "DSH_CRED_TEST: [nope]\n", `nest the existing 1 entry under`},
		{"the flat layout with several entries and a non-string value", "DSH_CRED_TEST: a\nDSH_CRED_OTHER: [b]\n", `nest the existing 2 entries under`},
		{"the flat layout with an empty value", "DSH_CRED_TEST: \"\"\n", `pre-release flat layout`},
		{"the flat layout with an unaddressable key", "not-a-ref: value\n", `pre-release flat layout`},
		{"the flat layout with a non-string key", "1: a\n", `pre-release flat layout`},
		{"the flat layout under document directives", "%YAML 1.2\n---\nDSH_CRED_TEST: a\n", `pre-release flat layout`},
		{"a future version", "version: 2\nrefs: {}\n", `this build reads version 1`},
		{"a non-mapping refs section", "version: 1\nrefs: nope\n", `"refs" .* must be a mapping`},
		{"a key that is not a POSIX identifier", "version: 1\nrefs:\n  not-a-ref: value\n", `credential ref`},
		{"a non-string value", "version: 1\nrefs:\n  DSH_CRED_TEST: 123\n", `must be a string`},
		{"an empty value", "version: 1\nrefs:\n  DSH_CRED_TEST: \"\"\n", `is empty`},
		{"a record key that is not scoped", "version: 1\nrecords:\n  codex:\n    kind: grant\n    payload: 1\n", `must be "<scope>/<id>"`},
		{"a record that is not a mapping", "version: 1\nrecords:\n  llm-pi-ai/codex: token\n", `record "llm-pi-ai/codex" .* must be a mapping`},
		{"a record with no kind", "version: 1\nrecords:\n  llm-pi-ai/codex:\n    payload: 1\n", `has no kind`},
		{"a record with an unknown kind", "version: 1\nrecords:\n  llm-pi-ai/codex:\n    kind: token\n", `unknown kind "token"`},
		{"a record with an unknown field", "version: 1\nrecords:\n  llm-pi-ai/codex:\n    kind: grant\n    payload: 1\n    extra: 2\n", `unknown field "extra"`},
		{"a grant with no payload", "version: 1\nrecords:\n  llm-pi-ai/codex:\n    kind: grant\n", `has no payload`},
		{"a non-finite payload number", "version: 1\nrecords:\n  llm-pi-ai/codex:\n    kind: grant\n    payload:\n      ratio: .inf\n", `non-finite number`},
		{"a cyclic payload", "version: 1\nrecords:\n  llm-pi-ai/codex:\n    kind: grant\n    payload: &loop\n      self: *loop\n", `is cyclic`},
		{"an api-key record with an empty key", "version: 1\nrecords:\n  llm-pi-ai/acme:\n    kind: api-key\n    key: \"\"\n", `non-string or empty key`},
		{"an api-key record env that is not a mapping", "version: 1\nrecords:\n  llm-pi-ai/acme:\n    kind: api-key\n    env: nope\n", `non-mapping env`},
		{"an api-key record env value that is empty", "version: 1\nrecords:\n  llm-pi-ai/acme:\n    kind: api-key\n    env:\n      AWS_PROFILE: \"\"\n", `env "AWS_PROFILE" .* must be a non-empty string`},
		{"duplicate keys", "version: 1\nrefs:\n  DSH_CRED_TEST: one\n  DSH_CRED_TEST: two\n", `invalid document`},
		{"malformed yaml", "DSH_CRED_TEST: \"unterminated\n", `invalid document`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := tempPath(t)
			writeCredentials(t, path, c.text)
			expectBootError(t, noWatch(path), c.pattern)
		})
	}
}

func TestReportsDuplicateKeysByCodeAndPosition(t *testing.T) {
	_, err := ParseCredentialsDocument("version: 1\nrefs:\n  DSH_CRED_TEST: one\n  DSH_CRED_TEST: two\n", "/f")
	if err == nil || err.Error() != "credentials-local: invalid document at /f: DUPLICATE_KEY at line 4, column 3" {
		t.Fatalf("%v", err)
	}
}

func TestNeverPutsACredentialValueInADiagnostic(t *testing.T) {
	path := tempPath(t)
	secret := "sk-live-DO-NOT-LOG-abcdef123456"
	writeCredentials(t, path, "DSH_CRED_TEST: \""+secret+"\n")
	err := expectBootError(t, noWatch(path), `invalid document`)
	expectErr(t, err, `line 2, column 1`)
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("diagnostic leaked the secret: %v", err)
	}
}

func TestBootsPastAnUnknownTopLevelKeyWarnsByNameAndKeepsItThroughAWrite(t *testing.T) {
	path := tempPath(t)
	t.Setenv("GITLAB_TOKEN", "")
	writeCredentials(t, path, "version: 1\nGITLAB_TOKEN: glpat-secret\nACCOUNT_ID: 9007199254740993\nrefs:\n  DSH_CRED_TEST: sk-file\n")
	b := boot(t, noWatch(path))
	expectResolved(t, b.service, testKey, "sk-file", "file")
	expectUnresolved(t, b.service, mustRef("GITLAB_TOKEN"))
	warnings := b.logs.warnings("ignoring unknown top-level")
	if len(warnings) != 1 || !strings.Contains(warnings[0], `"GITLAB_TOKEN", "ACCOUNT_ID"`) || !strings.Contains(warnings[0], path) {
		t.Fatalf("warnings: %v", warnings)
	}
	if strings.Contains(b.logs.all(), "glpat-secret") {
		t.Fatal("a value leaked into the logs")
	}
	if err := b.service.Set(otherKey, "sk-other"); err != nil {
		t.Fatal(err)
	}
	expectText(t, path, "version: 1\nGITLAB_TOKEN: glpat-secret\nACCOUNT_ID: 9007199254740993\nrefs:\n  DSH_CRED_TEST: sk-file\n  DSH_CRED_OTHER: sk-other\n")
}

func TestReadsAnEmptyDocumentAsAnEmptyStore(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "# nothing stored yet\n")
	b := boot(t, noWatch(path))
	expectUnresolved(t, b.service, testKey)
}

// describe('document writes')

func TestAddsAMissingKeyToAFresh0600DocumentAndEmitsTheCommit(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	seen := updates(t, b)
	if err := b.service.Set(testKey, "sk-fresh"); err != nil {
		t.Fatal(err)
	}
	expectText(t, path, "version: 1\nrefs:\n  DSH_CRED_TEST: sk-fresh\n")
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o", info.Mode().Perm())
	}
	expectResolved(t, b.service, testKey, "sk-fresh", "file")
	if got := seen.list(); len(got) != 1 || got[0] != string(testKey) {
		t.Fatalf("events %v", got)
	}
}

func TestPatchesOneEntryPreservingCommentsAndEveryUntouchedEntry(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  # deployment notes\n  DSH_CRED_OTHER: keep\n\n  # the one under edit\n  DSH_CRED_TEST: old\n")
	b := boot(t, noWatch(path))
	if err := b.service.Set(testKey, "new value!"); err != nil {
		t.Fatal(err)
	}
	expectText(t, path, "version: 1\nrefs:\n  # deployment notes\n  DSH_CRED_OTHER: keep\n\n  # the one under edit\n  DSH_CRED_TEST: new value!\n")
}

func TestRoundTripsValuesNoDotenvLineCouldRepresent(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	multiLine := "line one\nline two"
	mixedQuotes := "both ' and \""
	if err := b.service.Set(testKey, multiLine); err != nil {
		t.Fatal(err)
	}
	if err := b.service.Set(otherKey, mixedQuotes); err != nil {
		t.Fatal(err)
	}
	reread := boot(t, noWatch(path))
	expectResolved(t, reread.service, testKey, multiLine, "file")
	expectResolved(t, reread.service, otherKey, mixedQuotes, "file")
	expectDescribe(t, reread.service, testKey, credentials.CredentialInfo{Configured: true, Source: "file", Writable: true, Masked: "line " + strings.Repeat("•", 8) + " two"})
	// eemeli renders a new multi-line value as a block literal; quotes inside
	// a plain scalar need no quoting.
	expectText(t, path, "version: 1\nrefs:\n  DSH_CRED_TEST: |-\n    line one\n    line two\n  DSH_CRED_OTHER: both ' and \"\n")
}

func TestUnsetsOnlyTheOwningEntryWithItsOwnAnnotationAndKeepsAnAbsentUnsetSilent(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  # about the doomed one\n  DSH_CRED_TEST: gone\n  # about the survivor\n  DSH_CRED_OTHER: stays\n")
	b := boot(t, noWatch(path))
	seen := updates(t, b)
	if err := b.service.Unset(testKey); err != nil {
		t.Fatal(err)
	}
	expectText(t, path, "version: 1\nrefs:\n  # about the survivor\n  DSH_CRED_OTHER: stays\n")
	if err := b.service.Unset(testKey); err != nil {
		t.Fatal(err)
	}
	if got := seen.list(); len(got) != 1 || got[0] != string(testKey) {
		t.Fatalf("events %v", got)
	}
}

func TestRejectsEmptyValuesButLetsTheManagedValueReplaceTheEnvironment(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_TEST: stored\n")
	b := boot(t, noWatch(path))
	expectErr(t, b.service.Set(testKey, ""), `empty value`)
	t.Setenv("DSH_CRED_TEST", "shadowing")
	if err := b.service.Set(testKey, "next"); err != nil {
		t.Fatal(err)
	}
	expectResolved(t, b.service, testKey, "next", "file")
	if err := b.service.Unset(testKey); err != nil {
		t.Fatal(err)
	}
	expectResolved(t, b.service, testKey, "shadowing", "env")
}

func TestLeavesAnEmptyMappingAfterUnsettingTheOnlyEntry(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_TEST: only\n")
	b := boot(t, noWatch(path))
	if err := b.service.Unset(testKey); err != nil {
		t.Fatal(err)
	}
	expectText(t, path, "version: 1\nrefs: {}\n")
	reread := boot(t, noWatch(path))
	expectUnresolved(t, reread.service, testKey)
}

func TestFailsAWriteLoudWhenTheOnDiskDocumentBecameInvalid(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	writeCredentials(t, path, "DSH_CRED_TEST: \"unterminated\n")
	expectErr(t, b.service.Set(otherKey, "lands"), `invalid document`)
}

func TestChainsPastARejectedWriteSoOneBadValueCannotPoisonTheQueue(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	expectErr(t, b.service.Set(testKey, ""), `empty value`)
	if err := b.service.Set(otherKey, "lands"); err != nil {
		t.Fatal(err)
	}
	expectText(t, path, "version: 1\nrefs:\n  DSH_CRED_OTHER: lands\n")
}

func TestSerializesConcurrentWritesSoBothLandInTheOneDocument(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	errs := make(chan error, 2)
	go func() { errs <- b.service.Set(testKey, "one") }()
	go func() { errs <- b.service.Set(otherKey, "two") }()
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	text := readText(t, path)
	if text != "version: 1\nrefs:\n  DSH_CRED_TEST: one\n  DSH_CRED_OTHER: two\n" && text != "version: 1\nrefs:\n  DSH_CRED_OTHER: two\n  DSH_CRED_TEST: one\n" {
		t.Fatalf("%q", text)
	}
}

func TestRefusesWritesAfterDisposal(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	service := b.service
	b.dispose(t)
	expectErr(t, service.Set(testKey, "late"), `disposed`)
}

// describe('real hot reload')

func TestPublishesExternalEditsReplacesTheSnapshotWholesaleAndSuppressesSelfWrites(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_TEST: boot\n")
	b := boot(t, Config{Path: path, DebounceMs: floatp(10)})
	seen := updates(t, b)

	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_TEST: live\n  DSH_CRED_OTHER: extra\n")
	waitFor(t, func() bool { r := resolved(t, b.service, testKey); return r != nil && r.Value == "live" })

	// Wholesale replacement: an entry deleted on disk never lingers in memory.
	writeCredentials(t, path, "version: 1\nrefs:\n  DSH_CRED_TEST: live\n")
	waitFor(t, func() bool { return resolved(t, b.service, otherKey) == nil })

	before := len(seen.list())
	if err := b.service.Set(testKey, "self-written"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	// Exactly the committed write's own event: the watcher echo of our own
	// content is recognized by the text cache and publishes nothing extra.
	if got := len(seen.list()); got != before+1 {
		t.Fatalf("events %d, want %d", got, before+1)
	}
	expectResolved(t, b.service, testKey, "self-written", "file")
}
