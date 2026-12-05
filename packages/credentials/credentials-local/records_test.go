// Port of DSH packages/credentials/credentials-local/tests/records.spec.ts.
//
// The record half of the seam: the store keeps an owner's payload verbatim,
// presence rather than content answers "configured", and every write goes
// through one serialized read-modify-write.

package credentialslocal

import (
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"math/big"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
)

var (
	codexKey      = credentials.MustCredentialKey("llm-pi-ai", "openai-codex")
	bedrockKey    = credentials.MustCredentialKey("llm-pi-ai", "amazon-bedrock")
	otherOwnerKey = credentials.MustCredentialKey("llm-kimi", "openai-codex")
)

func grant(payload any) *credentials.CredentialRecord {
	return &credentials.CredentialRecord{Kind: credentials.KindGrant, Payload: payload}
}

func readRecord(t *testing.T, p credentials.CredentialProvider, key credentials.CredentialKey) *credentials.CredentialRecord {
	t.Helper()
	record, err := p.ReadRecord(key)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

// expectRecord compares as JSON content (DSH toEqual).
func expectRecord(t *testing.T, got, want *credentials.CredentialRecord) {
	t.Helper()
	if !sameJSONValue(recordObject(got), recordObject(want)) || (got == nil) != (want == nil) {
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(want)
		t.Fatalf("record: got %s, want %s", g, w)
	}
}

func mustPut(t *testing.T, p credentials.CredentialProvider, key credentials.CredentialKey, record *credentials.CredentialRecord) {
	t.Helper()
	if _, err := put(p, key, record); err != nil {
		t.Fatal(err)
	}
}

// describe('credential keys')

func TestCredentialKeysRejectASegmentThatIsNotALowercaseHyphenatedIdentifier(t *testing.T) {
	_, err := credentials.NewCredentialKey("llm-pi-ai", "OpenAI")
	expectErr(t, err, `credential key segment`)
	_, err = credentials.NewCredentialKey("", "codex")
	expectErr(t, err, `credential key segment`)
}

func TestCredentialKeysStayDisjointFromTheReferenceGrammar(t *testing.T) {
	_, err := credentials.NewCredentialRef(string(codexKey))
	expectErr(t, err, `credential ref`)
}

func TestCredentialKeysReadBackTheOwningPlugin(t *testing.T) {
	if credentials.CredentialKeyScope(codexKey) != "llm-pi-ai" || credentials.CredentialKeyScope(otherOwnerKey) != "llm-kimi" {
		t.Fatal("scope")
	}
}

func TestCredentialKeysAdmitAStoredKeyAndRefuseOneThatIsNotTwoSegments(t *testing.T) {
	if key, err := credentials.ParseCredentialKey("llm-pi-ai/openai-codex"); err != nil || key != codexKey {
		t.Fatal(key, err)
	}
	_, err := credentials.ParseCredentialKey("openai-codex")
	expectErr(t, err, `must be "<scope>/<id>"`)
	_, err = credentials.ParseCredentialKey("a/b/c")
	expectErr(t, err, `must be "<scope>/<id>"`)
}

// describe('record storage')

func TestReturnsAGrantPayloadExactlyAsItsOwnerWroteIt(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	payload := map[string]any{"type": "oauth", "access": "at", "refresh": "rt", "expires": int64(1786000000000), "accountId": "acct_1"}
	mustPut(t, b.service, codexKey, grant(payload))
	if got := readRecord(t, b.service, codexKey); !reflect.DeepEqual(got.Payload, payload) {
		t.Fatalf("%#v", got.Payload)
	}
	reread := boot(t, noWatch(path))
	if got := readRecord(t, reread.service, codexKey); !reflect.DeepEqual(got.Payload, payload) || got.Kind != credentials.KindGrant {
		t.Fatalf("%#v", got)
	}
}

func TestTreatsARecordCarryingNoKeyAndNoEnvironmentAsConfigured(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	mustPut(t, b.service, bedrockKey, &credentials.CredentialRecord{Kind: credentials.KindAPIKey})
	info, _ := b.service.DescribeRecord(bedrockKey)
	if info != (credentials.CredentialRecordInfo{Configured: true, Kind: credentials.KindAPIKey, Writable: true}) {
		t.Fatalf("%+v", info)
	}
}

func TestDescribesAnAbsentRecordAsUnconfiguredButWritable(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	info, _ := b.service.DescribeRecord(codexKey)
	if info != (credentials.CredentialRecordInfo{Configured: false, Writable: true}) {
		t.Fatalf("%+v", info)
	}
	if readRecord(t, b.service, codexKey) != nil {
		t.Fatal("record should be absent")
	}
}

func TestStoresProviderEnvironmentValuesBesideOrInsteadOfAKey(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	mustPut(t, b.service, bedrockKey, &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Env: map[string]string{"AWS_PROFILE": "prod"}})
	expectRecord(t, readRecord(t, b.service, bedrockKey), &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Env: map[string]string{"AWS_PROFILE": "prod"}})
}

func TestKeepsReferencesAndRecordsInOneDocumentWithoutEitherDisturbingTheOther(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	if err := b.service.Set(mustRef("DSH_RECORDS_KEY"), "sk-live"); err != nil {
		t.Fatal(err)
	}
	mustPut(t, b.service, codexKey, grant(map[string]any{"token": "t"}))
	expectText(t, path, "version: 1\nrefs:\n  DSH_RECORDS_KEY: sk-live\nrecords:\n"+
		"  llm-pi-ai/openai-codex:\n    kind: grant\n    payload:\n      token: t\n")
	expectResolved(t, b.service, mustRef("DSH_RECORDS_KEY"), "sk-live", "file")
}

func TestReadsEveryRecordShapeBackOffDisk(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrecords:\n"+
		"  llm-pi-ai/openai-codex:\n    kind: grant\n    payload:\n      access: at\n"+
		"  llm-pi-ai/amazon-bedrock:\n    kind: api-key\n    env:\n      AWS_PROFILE: prod\n"+
		"  llm-pi-ai/azure:\n    kind: api-key\n    key: sk-azure\n"+
		"  llm-pi-ai/both:\n    kind: api-key\n    key: sk-both\n    env:\n      REGION: eu\n"+
		"  llm-pi-ai/ambient:\n    kind: api-key\n")
	b := boot(t, noWatch(path))
	expectRecord(t, readRecord(t, b.service, codexKey), grant(map[string]any{"access": "at"}))
	expectRecord(t, readRecord(t, b.service, bedrockKey), &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Env: map[string]string{"AWS_PROFILE": "prod"}})
	expectRecord(t, readRecord(t, b.service, credentials.MustCredentialKey("llm-pi-ai", "azure")), &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Key: "sk-azure"})
	expectRecord(t, readRecord(t, b.service, credentials.MustCredentialKey("llm-pi-ai", "both")), &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Key: "sk-both", Env: map[string]string{"REGION": "eu"}})
	expectRecord(t, readRecord(t, b.service, credentials.MustCredentialKey("llm-pi-ai", "ambient")), &credentials.CredentialRecord{Kind: credentials.KindAPIKey})
}

func TestPublishesARecordAnExternalEditReshapedWhateverShapeItTook(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	mustPut(t, b.service, codexKey, grant(map[string]any{"scopes": []any{"a"}}))
	seen := recordUpdates(t, b)
	for _, payload := range []string{"[1]", "{a: 1}", "{a: 1, b: 2}"} {
		writeCredentials(t, path, "version: 1\nrecords:\n  llm-pi-ai/openai-codex:\n    kind: grant\n    payload: "+payload+"\n")
		// Any write folds the unobserved document in before committing its own.
		mustPut(t, b.service, bedrockKey, &credentials.CredentialRecord{Kind: credentials.KindAPIKey})
	}
	count := 0
	for _, key := range seen.list() {
		if key == string(codexKey) {
			count++
		}
	}
	if count != 3 {
		t.Fatalf("codex updates %d: %v", count, seen.list())
	}
	expectRecord(t, readRecord(t, b.service, codexKey), grant(map[string]any{"a": 1, "b": 2}))
}

func TestKeepsTwoOwnersOfTheSameProviderIDApart(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	mustPut(t, b.service, codexKey, grant(map[string]any{"owner": "pi-ai"}))
	mustPut(t, b.service, otherOwnerKey, grant(map[string]any{"owner": "kimi"}))
	expectRecord(t, readRecord(t, b.service, codexKey), grant(map[string]any{"owner": "pi-ai"}))
	expectRecord(t, readRecord(t, b.service, otherOwnerKey), grant(map[string]any{"owner": "kimi"}))
}

// describe('record mutation')

func TestShowsTheMutationTheRecordAsItStandsAndCommitsItsReplacement(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	mustPut(t, b.service, codexKey, grant(map[string]any{"expires": 1}))
	var seen []*credentials.CredentialRecord
	next, err := b.service.ModifyRecord(codexKey, func(current *credentials.CredentialRecord) (*credentials.CredentialRecord, error) {
		seen = append(seen, current)
		return grant(map[string]any{"expires": 2}), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 {
		t.Fatal(seen)
	}
	expectRecord(t, seen[0], grant(map[string]any{"expires": 1}))
	expectRecord(t, next, grant(map[string]any{"expires": 2}))
}

func TestLeavesTheEntryUntouchedWhenTheMutationDeclines(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	mustPut(t, b.service, codexKey, grant(map[string]any{"expires": 1}))
	before := readText(t, path)
	seen := recordUpdates(t, b)
	result, err := b.service.ModifyRecord(codexKey, func(*credentials.CredentialRecord) (*credentials.CredentialRecord, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	expectRecord(t, result, grant(map[string]any{"expires": 1}))
	expectText(t, path, before)
	if len(seen.list()) != 0 {
		t.Fatal(seen.list())
	}
}

func TestAnnouncesACommittedWriteAndACommittedDeleteAndStaysSilentOnAnAbsentDelete(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	seen := recordUpdates(t, b)
	mustPut(t, b.service, codexKey, grant(1))
	if err := b.service.DeleteRecord(codexKey); err != nil {
		t.Fatal(err)
	}
	if err := b.service.DeleteRecord(codexKey); err != nil {
		t.Fatal(err)
	}
	if got := seen.list(); !reflect.DeepEqual(got, []string{string(codexKey), string(codexKey)}) {
		t.Fatal(got)
	}
	if readRecord(t, b.service, codexKey) != nil {
		t.Fatal("record should be gone")
	}
}

func TestRemovesALaterRecordWithoutDisturbingTheAnnotationAboveTheFirst(t *testing.T) {
	path := tempPath(t)
	writeCredentials(t, path, "version: 1\nrecords:\n  # the one to keep\n"+
		"  llm-pi-ai/openai-codex:\n    kind: grant\n    payload: 1\n"+
		"  llm-pi-ai/amazon-bedrock:\n    kind: api-key\n")
	b := boot(t, noWatch(path))
	if err := b.service.DeleteRecord(bedrockKey); err != nil {
		t.Fatal(err)
	}
	expectText(t, path, "version: 1\nrecords:\n  # the one to keep\n"+
		"  llm-pi-ai/openai-codex:\n    kind: grant\n    payload: 1\n")
}

func TestFoldsAnUnobservedExternalRecordEditIntoAWriteInsteadOfOverwritingIt(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	mustPut(t, b.service, codexKey, grant(map[string]any{"v": 1}))
	writeCredentials(t, path, "version: 1\nrecords:\n"+
		"  llm-pi-ai/openai-codex:\n    kind: grant\n    payload:\n      v: 1\n"+
		"  llm-pi-ai/amazon-bedrock:\n    kind: api-key\n    env:\n      AWS_PROFILE: prod\n")
	mustPut(t, b.service, codexKey, grant(map[string]any{"v": 2}))
	expectRecord(t, readRecord(t, b.service, bedrockKey), &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Env: map[string]string{"AWS_PROFILE": "prod"}})
	expectRecord(t, readRecord(t, b.service, codexKey), grant(map[string]any{"v": 2}))
}

func TestKeepsBothRecordsWhenTwoProvidersWriteTheSameDocumentConcurrently(t *testing.T) {
	path := tempPath(t)
	first := boot(t, noWatch(path))
	second := boot(t, noWatch(path))
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for _, w := range []struct {
		p   credentials.CredentialProvider
		key credentials.CredentialKey
	}{{first.service, codexKey}, {second.service, bedrockKey}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for v := 1; v <= 3; v++ {
				_, err := put(w.p, w.key, grant(map[string]any{"v": v}))
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	reread := boot(t, noWatch(path))
	expectRecord(t, readRecord(t, reread.service, codexKey), grant(map[string]any{"v": 3}))
	expectRecord(t, readRecord(t, reread.service, bedrockKey), grant(map[string]any{"v": 3}))
}

func TestEnumeratesStoredRecordsByAddressAndTagNeverByValue(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	mustPut(t, b.service, codexKey, grant(map[string]any{"secret": "do-not-list"}))
	mustPut(t, b.service, bedrockKey, &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Key: "sk-listed"})
	listed, err := b.service.ListRecords()
	if err != nil {
		t.Fatal(err)
	}
	want := []credentials.CredentialRecordEntry{{Key: codexKey, Kind: credentials.KindGrant}, {Key: bedrockKey, Kind: credentials.KindAPIKey}}
	if !reflect.DeepEqual(listed, want) {
		t.Fatal(listed)
	}
	encoded, _ := json.Marshal(listed)
	if strings.Contains(string(encoded), "do-not-list") || strings.Contains(string(encoded), "sk-listed") {
		t.Fatal(string(encoded))
	}
}

func TestRefusesAPayloadThisDocumentCouldNotReadBack(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	for _, payload := range []any{
		map[string]any{"at": time.Unix(0, 0)},
		map[string]any{"size": big.NewInt(1)},
		map[string]any{"run": func() {}},
		map[string]any{"ratio": math.NaN()},
	} {
		_, err := put(b.service, codexKey, grant(payload))
		expectErr(t, err, `record "llm-pi-ai/openai-codex" payload`)
	}
	if readRecord(t, b.service, codexKey) != nil {
		t.Fatal("nothing should be stored")
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("document should not exist: %v", err)
	}
}

func TestRefusesACyclicPayload(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	cyclic := map[string]any{}
	cyclic["self"] = cyclic
	_, err := put(b.service, codexKey, grant(cyclic))
	expectErr(t, err, `record "llm-pi-ai/openai-codex" payload is cyclic`)
}

func TestRefusesAnAPIKeyRecordThisDocumentCouldNotReadBack(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	// DSH's `key: ""` case has no Go spelling: an empty Key is absence.
	_, err := put(b.service, codexKey, &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Env: map[string]string{"not a name": "value"}})
	expectErr(t, err, `must match`)
	_, err = put(b.service, codexKey, &credentials.CredentialRecord{Kind: credentials.KindAPIKey, Env: map[string]string{"AWS_REGION": ""}})
	expectErr(t, err, `non-empty string`)
	if readRecord(t, b.service, codexKey) != nil {
		t.Fatal("nothing should be stored")
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("document should not exist: %v", err)
	}
}

func TestRefusesRecordWritesOnceDisposed(t *testing.T) {
	b := boot(t, noWatch(tempPath(t)))
	service := b.service
	b.dispose(t)
	_, err := put(service, codexKey, grant(1))
	expectErr(t, err, `disposed`)
	expectErr(t, service.DeleteRecord(codexKey), `disposed`)
}

// Byte-compat spec for the browser-session grant the authentication-token
// plugin stores (an OrderedObject payload keeps its field order).
func TestWritesAnOrderedGrantPayloadAsDSHDoes(t *testing.T) {
	path := tempPath(t)
	b := boot(t, noWatch(path))
	secret := "Zx9-k_3vQ2mN8pL0wR5tY7uI1oP4aS6dF8gH0jK2lZ4"
	key := credentials.MustCredentialKey("client-connection", "browser-session")
	payload := &credentials.OrderedObject{Fields: []credentials.OrderedField{{Key: "version", Value: 1}, {Key: "secret", Value: secret}}}
	mustPut(t, b.service, key, grant(payload))
	expectText(t, path, "version: 1\nrecords:\n  client-connection/browser-session:\n    kind: grant\n    payload:\n      version: 1\n      secret: "+secret+"\n")
	reread := boot(t, noWatch(path))
	got := readRecord(t, reread.service, key)
	if !reflect.DeepEqual(got.Payload, map[string]any{"version": int64(1), "secret": secret}) {
		t.Fatalf("%#v", got.Payload)
	}
}
