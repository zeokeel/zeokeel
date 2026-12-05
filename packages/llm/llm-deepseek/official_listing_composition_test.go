// Port of the two loader-composition cases of DSH
// packages/llm/llm-deepseek/tests/loader-composition.spec.ts that follow the
// official `/models` listing: the composed profile's route resolves the
// listing with the stored credential, and an edited catalog in the settings
// document takes over from it and gives it back.
//
// DSH replaces the global `fetch`; the Go listing request goes through
// net/http's default transport (packages/llm/llm-deepseek `RequestModelListing`
// over `defaultHTTPClient`), so the process default transport is the seam —
// nothing leaves the machine.

package llmdeepseek_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/settings/settings"
)

// listingSettingsNamespace is the route's settings namespace (the spec's `NS`).
const listingSettingsNamespace = "llm-deepseek"

// listingTransport answers the official `/models` endpoint and records the
// credential header of every request, like the spec's `fetch` spy.
type listingTransport struct {
	mu    sync.Mutex
	body  string
	keys  []string
	paths []string
}

// RoundTrip implements http.RoundTripper.
func (t *listingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.paths = append(t.paths, request.URL.String())
	t.keys = append(t.keys, request.Header.Get("x-api-key"))
	body := t.body
	t.mu.Unlock()
	if request.Method != http.MethodGet || request.URL.String() != "https://api.deepseek.com/models" {
		return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("{}")),
			Header: http.Header{"Content-Type": {"application/json"}}, Request: request}, nil
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)),
		Header: http.Header{"Content-Type": {"application/json"}}, Request: request}, nil
}

// servedKeys lists the credential header of every served request.
func (t *listingTransport) servedKeys() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string{}, t.keys...)
}

// installListing answers `/models` with body for the duration of the test.
func installListing(t *testing.T, body string) *listingTransport {
	t.Helper()
	transport := &listingTransport{body: body}
	previous := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = previous })
	return transport
}

// modelIDs lists the catalog's model ids in catalog order.
func modelIDs(t *testing.T, runtime *llm.LlmRuntime) []string {
	t.Helper()
	models, err := runtime.ListModels("deepseek-official")
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(models))
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	return ids
}

// badgeRows lists `[id, badge]` for the catalog, in catalog order.
func badgeRows(t *testing.T, runtime *llm.LlmRuntime) [][2]any {
	t.Helper()
	models, err := runtime.ListModels("deepseek-official")
	if err != nil {
		t.Fatal(err)
	}
	rows := make([][2]any, 0, len(models))
	for _, model := range models {
		var badge any
		if model.Badge != nil {
			if err := json.Unmarshal([]byte(mustJSON(t, model.Badge)), &badge); err != nil {
				t.Fatal(err)
			}
		}
		rows = append(rows, [2]any{model.ID, badge})
	}
	return rows
}

// capturedStderr collects everything the process writes to stderr until the
// returned function is called.
func capturedStderr(t *testing.T) func() string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stderr
	os.Stderr = writer
	collected := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(reader)
		collected <- string(data)
	}()
	var (
		once sync.Once
		text string
	)
	finish := func() string {
		once.Do(func() {
			if os.Stderr == writer {
				os.Stderr = previous
			}
			_ = writer.Close()
			text = <-collected
			_ = reader.Close()
		})
		return text
	}
	t.Cleanup(func() {
		if os.Stderr == writer {
			os.Stderr = previous
		}
		_ = writer.Close()
	})
	return finish
}

// settingsOf resolves the composed profile's settings service.
func settingsOf(t *testing.T, composition *composition) (*settings.SettingsForms, bool) {
	t.Helper()
	service, ok := cordis.Get(composition.root, settings.Key)
	if !ok || service == nil {
		t.Fatal("the composed profile has no settings service")
	}
	return service, true
}

// TestLoaderCompositionFollowsTheOfficialModelListing pins DSH's "follows the
// official model listing and reloads it once the customized catalog is
// restored": the listing is resolved with the stored key, an edited catalog
// replaces it, and unsetting the edit reloads the listing.
func TestLoaderCompositionFollowsTheOfficialModelListing(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	messages := `"api_capabilities":{"anthropic_messages":{}}`
	transport := installListing(t, `{"data":[`+
		`{"id":"deepseek-flash",`+messages+`},`+
		`{"id":"deepseek-v5",`+messages+`,"client_requirements":{"deepseek-harness":{"min_version":"0.0.1"}}}`+
		`]}`)
	composition := bootComposition(t, compositionOptions{withDynamic: true, baseURL: "https://api.deepseek.com/anthropic"})
	ids := func() []string { return modelIDs(t, composition.runtime) }
	if got := strings.Join(ids(), ","); got != "deepseek-flash,deepseek-v5" {
		t.Fatalf("listed ids = %q", got)
	}
	// The Models page writes these path operations for an edited catalog and
	// for Restore defaults.
	settingsService, _ := settingsOf(t, composition)
	if err := settingsService.Mutate(listingSettingsNamespace, []settings.SettingsPathOp{
		{Op: "set", Path: []string{"models"}, Value: []any{map[string]any{"id": "custom"}}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ids(), ","); got != "custom" {
		t.Fatalf("customized ids = %q", got)
	}
	if keys := transport.servedKeys(); strings.Join(keys, ",") != "boot-key" {
		t.Fatalf("listing keys after the edit = %v", keys)
	}
	if err := settingsService.Mutate(listingSettingsNamespace, []settings.SettingsPathOp{
		{Op: "unset", Path: []string{"models"}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ids(), ","); got != "deepseek-flash,deepseek-v5" {
		t.Fatalf("restored ids = %q", got)
	}
	if keys := transport.servedKeys(); strings.Join(keys, ",") != "boot-key,boot-key" {
		t.Fatalf("listing keys after the restore = %v", keys)
	}
}

// TestLoaderCompositionAdvertisesListedBadges pins DSH's "advertises listed
// badges through the composed route and drops them with a customized catalog":
// a well-formed listed badge reaches the catalog, a malformed one is reported
// once and omitted, and an edited catalog carries no listed badges.
func TestLoaderCompositionAdvertisesListedBadges(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	messages := `"api_capabilities":{"anthropic_messages":{}}`
	installListing(t, `{"data":[`+
		`{"id":"deepseek-flash",`+messages+`,"client_metadata":{"deepseek-harness":{"badge":{"text":{"en":"New","zh":"新"},"tone":"info"}}}},`+
		`{"id":"deepseek-v4-pro",`+messages+`,"client_metadata":{"deepseek-harness":{"badge":{"text":"far too long a badge"}}}}`+
		`]}`)
	finish := capturedStderr(t)
	composition := bootComposition(t, compositionOptions{withDynamic: true, baseURL: "https://api.deepseek.com/anthropic"})
	rows := badgeRows(t, composition.runtime)
	if len(rows) != 2 {
		t.Fatalf("badge rows = %v", rows)
	}
	if rows[0][1] == nil {
		t.Fatalf("the listed badge is missing: %v", rows)
	}
	if got := mustJSON(t, rows[0][1]); got != `{"text":{"en":"New","zh":"新"},"tone":"info"}` {
		t.Fatalf("the listed badge = %s", got)
	}
	if rows[1][1] != nil {
		t.Fatalf("the malformed badge reached the catalog: %v", rows[1])
	}
	reported := finish()
	if !regexp.MustCompile(`\[llm-deepseek-api-key\] model "deepseek-v4-pro" shows no badge: `).MatchString(reported) {
		t.Fatalf("the dropped badge was not reported: %q", reported)
	}
	if strings.Count(reported, `model "deepseek-v4-pro" shows no badge`) != 1 {
		t.Fatalf("the dropped badge was reported %d times: %q",
			strings.Count(reported, `model "deepseek-v4-pro" shows no badge`), reported)
	}
	settingsService, _ := settingsOf(t, composition)
	if err := settingsService.Mutate(listingSettingsNamespace, []settings.SettingsPathOp{
		{Op: "set", Path: []string{"models"}, Value: []any{map[string]any{"id": "deepseek-flash"}}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if rows := badgeRows(t, composition.runtime); len(rows) != 1 || rows[0][0] != "deepseek-flash" || rows[0][1] != nil {
		t.Fatalf("customized badge rows = %v", rows)
	}
}
