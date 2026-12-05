// Port of DSH packages/llm/llm-deepseek/tests/upload-index.spec.ts.

package llmdeepseek

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

var (
	testAttachment = llm.AttachmentID("sha256:" + strings.Repeat("a", 64))
	testVariant    = llm.ImageVariantID("sha256:" + strings.Repeat("b", 64))
)

func uploadRecord(scope DeepSeekFileScope, variant llm.ImageVariantID, fileID string, createdAt float64) DeepSeekUploadRecord {
	return DeepSeekUploadRecord{Scope: scope, AttachmentID: testAttachment, VariantID: variant, FileID: DeepSeekFileID(fileID), Bytes: 3, CreatedAt: createdAt, ExpiresAt: 10_000}
}

func getRecord(t *testing.T, index *DeepSeekUploadIndex, scope DeepSeekFileScope, variant llm.ImageVariantID, now, margin float64) *DeepSeekUploadRecord {
	t.Helper()
	record, err := index.Get(context.Background(), scope, variant, now, margin)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestUploadIndexScopeNormalizesTrailingSlashes(t *testing.T) {
	if DeepSeekFileScopeOf("https://api.deepseek.com///", "key") != DeepSeekFileScopeOf("https://api.deepseek.com", "key") {
		t.Fatal("scope differs")
	}
}

func TestUploadIndexIsolatesNamespacesAndMargin(t *testing.T) {
	index := NewDeepSeekUploadIndex(filepath.Join(t.TempDir(), "index.json"))
	first := DeepSeekFileScopeOf("https://api.deepseek.com", "first-key")
	second := DeepSeekFileScopeOf("https://api.deepseek.com", "second-key")
	record := uploadRecord(first, testVariant, "file-api-one", 1_000)
	if commit, err := index.Commit(record, 1_000, 1_000); err != nil || !commit.Accepted {
		t.Fatal(commit, err)
	}
	if got := getRecord(t, index, first, testVariant, 1_000, 1_000); got == nil || *got != record {
		t.Fatal(got)
	}
	if getRecord(t, index, second, testVariant, 1_000, 1_000) != nil || getRecord(t, index, first, testVariant, 9_000, 1_000) != nil {
		t.Fatal("record leaked")
	}
}

func TestUploadIndexCrossProcessWinnerAndExactRemoval(t *testing.T) {
	index := NewDeepSeekUploadIndex(filepath.Join(t.TempDir(), "index.json"))
	scope := DeepSeekFileScopeOf("https://api.deepseek.com", "key")
	first := uploadRecord(scope, testVariant, "file-api-first", 1)
	duplicate := first
	duplicate.FileID = "file-api-duplicate"
	if _, err := index.Commit(first, 1, 1); err != nil {
		t.Fatal(err)
	}
	if commit, _ := index.Commit(duplicate, 2, 1); commit.Accepted || commit.Record != first {
		t.Fatalf("%+v", commit)
	}
	_ = index.Remove(scope, []FileGeneration{{VariantID: testVariant, FileID: duplicate.FileID}})
	if got := getRecord(t, index, scope, testVariant, 2, 1); got == nil || *got != first {
		t.Fatal(got)
	}
	_ = index.Remove(scope, []FileGeneration{{VariantID: testVariant, FileID: first.FileID}})
	if getRecord(t, index, scope, testVariant, 2, 1) != nil {
		t.Fatal("not removed")
	}
	records := map[string]DeepSeekUploadRecord{}
	for _, digest := range []string{"b", "c", "d"} {
		records[digest] = uploadRecord(scope, llm.ImageVariantID("sha256:"+strings.Repeat(digest, 64)), "file-api-"+digest, 1)
		_, _ = index.Commit(records[digest], 1, 1)
	}
	_ = index.Remove(scope, []FileGeneration{
		{VariantID: records["b"].VariantID, FileID: records["b"].FileID}, {VariantID: records["c"].VariantID, FileID: records["c"].FileID},
		{VariantID: records["d"].VariantID, FileID: "file-api-superseded"},
	})
	if getRecord(t, index, scope, records["b"].VariantID, 2, 1) != nil || getRecord(t, index, scope, records["c"].VariantID, 2, 1) != nil {
		t.Fatal("not removed")
	}
	if got := getRecord(t, index, scope, records["d"].VariantID, 2, 1); got == nil || *got != records["d"] {
		t.Fatal(got)
	}
}

func TestUploadIndexRepairsCorruptCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.json")
	if err := os.WriteFile(path, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	index := NewDeepSeekUploadIndex(path)
	scope := DeepSeekFileScopeOf("https://api.deepseek.com", "key")
	record := uploadRecord(scope, testVariant, "file-api-repaired", 1)
	if getRecord(t, index, scope, testVariant, 1, 1) != nil {
		t.Fatal("corrupt cache read")
	}
	if commit, err := index.Commit(record, 1, 1); err != nil || !commit.Accepted || commit.Record != record {
		t.Fatal(commit, err)
	}
	if got := getRecord(t, index, scope, testVariant, 1, 1); got == nil || *got != record {
		t.Fatal(got)
	}
	data, _ := os.ReadFile(path)
	var stored map[string]any
	_ = json.Unmarshal(data, &stored)
	if stored["formatVersion"] != 3.0 || !strings.HasSuffix(string(data), "\n") {
		t.Fatal(string(data))
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode())
	}
	if err := index.Clear(scope); err != nil || getRecord(t, index, scope, testVariant, 1, 1) != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(scope, DeepSeekFileScopeOf("https://api.deepseek.com/", "key")) {
		t.Fatal("scope")
	}
}
