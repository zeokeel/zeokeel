// Port of DSH packages/experimental/translator/tests/translator.spec.ts
// (anonymous translator) and its tests/fixtures/cordis.yml composition.

package translator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

const googlePayload = `[[["你好","Hello",null,null],["，世界。","world",null,null]],null,"en"]`
const bingPayload = `[{"translations":[{"text":"你好，世界。","to":"zh-Hans"}]}]`

func queryMap(values url.Values) map[string]string {
	out := map[string]string{}
	for key := range values {
		out[key] = values.Get(key)
	}
	return out
}

func formOf(t *testing.T, body string) url.Values {
	t.Helper()
	values, err := url.ParseQuery(body)
	if err != nil {
		t.Fatal(err)
	}
	return values
}

func TestUsesExplicitlySelectedGoogleWithAutomaticDetection(t *testing.T) {
	f := fixture(t, func(w http.ResponseWriter, _ *http.Request, _ string) { writeJSON(w, googlePayload) }, nil)
	spec := mustResolve(t, f.translator, TranslationRequest{Text: "Hello world.", TargetLanguage: "zh", Provider: "google"})
	if !reflect.DeepEqual(spec, TranslationSpec{Text: "Hello world.", TargetLanguage: "zh", SourceLanguage: "auto", Provider: "google"}) {
		t.Fatalf("%+v", spec)
	}
	if f.translator.MaxTextChars() != 4000 {
		t.Fatal(f.translator.MaxTextChars())
	}
	if got := mustTranslate(t, f.translator, spec); got != "你好，世界。" {
		t.Fatal(got)
	}
	request := f.requests.all()[0]
	if request.method != "POST" || request.headers.Get("content-type") != "application/x-www-form-urlencoded" {
		t.Fatalf("%s %s", request.method, request.headers.Get("content-type"))
	}
	if got := queryMap(request.url.Query()); !reflect.DeepEqual(got, map[string]string{"fixture": "retained"}) {
		t.Fatal(got)
	}
	if got := queryMap(formOf(t, request.body)); !reflect.DeepEqual(got, map[string]string{"client": "gtx", "sl": "auto", "tl": "zh-CN", "dt": "t", "q": "Hello world."}) {
		t.Fatal(got)
	}
	if request.headers.Get("cookie") != "" || request.headers.Get("authorization") != "" {
		t.Fatal(request.headers)
	}
}

func TestUsesBingByDefaultAndExplicitProviderOverrides(t *testing.T) {
	f := fixture(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		if strings.HasPrefix(r.URL.Path, "/bing") {
			writeJSON(w, bingPayload)
		} else {
			writeJSON(w, googlePayload)
		}
	}, nil)
	if mustResolve(t, f.translator, TranslationRequest{Text: "hello", TargetLanguage: "zh-Hans"}).Provider != "bing" {
		t.Fatal("default provider")
	}
	if got := mustTranslate(t, f.translator, mustResolve(t, f.translator, TranslationRequest{Text: "hello", TargetLanguage: "zh-Hans"})); got != "你好，世界。" {
		t.Fatal(got)
	}
	if f.requests.all()[0].url.Query().Has("from") {
		t.Fatal("from retained")
	}
	if got := mustTranslate(t, f.translator, mustResolve(t, f.translator, TranslationRequest{Text: "hello", TargetLanguage: "en", SourceLanguage: "zh-Hant"})); got != "你好，世界。" {
		t.Fatal(got)
	}
	explicit := f.requests.all()[1]
	if explicit.method != "POST" || explicit.headers.Get("content-type") != "application/json" || explicit.body != `["hello"]` {
		t.Fatalf("%+v", explicit)
	}
	if got := queryMap(explicit.url.Query()); !reflect.DeepEqual(got, map[string]string{"from": "zh-Hant", "to": "en", "isEnterpriseClient": "false"}) {
		t.Fatal(got)
	}
	if got := mustTranslate(t, f.translator, mustResolve(t, f.translator, TranslationRequest{Text: "hello", TargetLanguage: "zh-TW", SourceLanguage: "en", Provider: "google"})); got != "你好，世界。" {
		t.Fatal(got)
	}
	form := formOf(t, f.requests.all()[2].body)
	if form.Get("tl") != "zh-TW" || form.Get("sl") != "en" {
		t.Fatal(form)
	}
}

func TestMapsSimplifiedAndTraditionalTagsToBingCodes(t *testing.T) {
	f := fixture(t, func(w http.ResponseWriter, _ *http.Request, _ string) { writeJSON(w, bingPayload) }, nil)
	mustTranslate(t, f.translator, mustResolve(t, f.translator, TranslationRequest{Text: "你好", TargetLanguage: "zh-HK", SourceLanguage: "zh-CN", Provider: "bing"}))
	if got := queryMap(f.requests.all()[0].url.Query()); !reflect.DeepEqual(got, map[string]string{"from": "zh-Hans", "to": "zh-Hant", "isEnterpriseClient": "false"}) {
		t.Fatal(got)
	}
}

func TestReturnsEmptyTextLocallyAndAcceptsExactUTF16Limit(t *testing.T) {
	f := fixture(t, func(w http.ResponseWriter, _ *http.Request, _ string) { writeJSON(w, googlePayload) },
		map[string]any{"maxTextChars": 2.0, "provider": "google"})
	if got := mustTranslate(t, f.translator, mustResolve(t, f.translator, TranslationRequest{Text: "", TargetLanguage: "zh"})); got != "" {
		t.Fatal(got)
	}
	if len(f.requests.all()) != 0 {
		t.Fatal("empty text was sent")
	}
	mustTranslate(t, f.translator, mustResolve(t, f.translator, TranslationRequest{Text: "😀", TargetLanguage: "zh"}))
	if len(f.requests.all()) != 1 {
		t.Fatal(len(f.requests.all()))
	}
	_, err := f.translator.Resolve(TranslationRequest{Text: "😀a", TargetLanguage: "zh"})
	if _, ok := AsTranslationError(err); !ok {
		t.Fatal(err)
	}
	oversized := TranslationSpec{Text: "😀a", TargetLanguage: "zh", SourceLanguage: "auto", Provider: "google"}
	_, err = f.translator.Translate(oversized, nil)
	expectCode(t, err, CodeTextLimit, "")
	if len(f.requests.all()) != 1 {
		t.Fatal(len(f.requests.all()))
	}
}

func TestReportsHTTPStatusWithoutProviderContentOrFallback(t *testing.T) {
	for _, status := range []int{400, 429, 503, 304} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f := fixture(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte("private source text"))
			}, nil)
			_, err := f.translator.Translate(mustResolve(t, f.translator, TranslationRequest{Text: "private source text", TargetLanguage: "zh", Provider: "google"}), nil)
			expectCode(t, err, CodeHTTPError, fmt.Sprintf("google translation failed (HTTP %d)", status))
			if len(f.requests.all()) != 1 {
				t.Fatal(len(f.requests.all()))
			}
		})
	}
}

func TestRejectsRedirectsWithoutContactingRedirectedEndpoint(t *testing.T) {
	f := fixture(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.Header().Set("location", "/other-provider")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}, nil)
	_, err := f.translator.Translate(mustResolve(t, f.translator, TranslationRequest{Text: "hello", TargetLanguage: "zh"}), nil)
	expectCode(t, err, CodeRequestFailed, "")
	if len(f.requests.all()) != 1 {
		t.Fatal(len(f.requests.all()))
	}
}

func TestNormalizesDisconnectedProviderIntoSafeTransportFailure(t *testing.T) {
	f := fixture(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}, nil)
	_, err := f.translator.Translate(mustResolve(t, f.translator, TranslationRequest{Text: "private source text", TargetLanguage: "zh", Provider: "google"}), nil)
	expectCode(t, err, CodeRequestFailed, "google translation request failed")
}

func TestRejectsMissingBodiesAndInvalidJSON(t *testing.T) {
	empty := true
	f := fixture(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		if empty {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte("not JSON"))
	}, nil)
	spec := mustResolve(t, f.translator, TranslationRequest{Text: "hello", TargetLanguage: "zh"})
	_, err := f.translator.Translate(spec, nil)
	expectCode(t, err, CodeInvalidResponse, "")
	empty = false
	_, err = f.translator.Translate(spec, nil)
	expectCode(t, err, CodeInvalidResponse, "")
}

func TestRejectsMalformedGoogleResponse(t *testing.T) {
	for _, payload := range []string{`null`, `{}`, `[]`, `[null]`, `[[]]`, `[["not a segment"]]`, `[[[null]]]`} {
		t.Run(payload, func(t *testing.T) {
			f := fixture(t, func(w http.ResponseWriter, _ *http.Request, _ string) { writeJSON(w, payload) }, nil)
			_, err := f.translator.Translate(mustResolve(t, f.translator, TranslationRequest{Text: "hello", TargetLanguage: "zh", Provider: "google"}), nil)
			expectCode(t, err, CodeInvalidResponse, "")
		})
	}
}

func TestRejectsMalformedBingResponse(t *testing.T) {
	for _, payload := range []string{`null`, `[]`, `[1]`, `[null]`, `[{}]`, `[{"translations":null}]`, `[{"translations":[]}]`,
		`[{"translations":[1]}]`, `[{"translations":[null]}]`, `[{"translations":[{}]}]`, `[{"translations":[{"text":1}]}]`} {
		t.Run(payload, func(t *testing.T) {
			f := fixture(t, func(w http.ResponseWriter, _ *http.Request, _ string) { writeJSON(w, payload) }, nil)
			_, err := f.translator.Translate(mustResolve(t, f.translator, TranslationRequest{Text: "hello", TargetLanguage: "zh", Provider: "bing"}), nil)
			expectCode(t, err, CodeInvalidResponse, "")
		})
	}
}

func TestEnforcesResponseByteLimitsOnMultibyteText(t *testing.T) {
	payload := `[[["中"]]]`
	bytes := len(payload)
	exact := fixture(t, func(w http.ResponseWriter, _ *http.Request, _ string) { writeJSON(w, payload) }, map[string]any{"maxResponseBytes": float64(bytes)})
	if got := mustTranslate(t, exact.translator, mustResolve(t, exact.translator, TranslationRequest{Text: "hello", TargetLanguage: "zh", Provider: "google"})); got != "中" {
		t.Fatal(got)
	}
	short := fixture(t, func(w http.ResponseWriter, _ *http.Request, _ string) { writeJSON(w, payload) }, map[string]any{"maxResponseBytes": float64(bytes - 1)})
	_, err := short.translator.Translate(mustResolve(t, short.translator, TranslationRequest{Text: "hello", TargetLanguage: "zh", Provider: "google"}), nil)
	expectCode(t, err, CodeResponseLimit, "")
}

func TestPreservesCallerCancellationBeforeAdmissionAndDuringIntake(t *testing.T) {
	for _, reason := range []error{errors.New("consumer stopped translation"), timeout.NewTimeoutReason("TRANSLATION_TIMEOUT", 1)} {
		t.Run(reason.Error(), func(t *testing.T) {
			entered := make(chan struct{}, 1)
			f := fixture(t, holdOpen(entered), nil)
			spec := mustResolve(t, f.translator, TranslationRequest{Text: "hello", TargetLanguage: "zh"})
			_, err := f.translator.Translate(spec, abortedContext(reason))
			expectSame(t, err, reason)
			if len(f.requests.all()) != 0 {
				t.Fatal("aborted request was sent")
			}
			signal, cancel := context.WithCancelCause(context.Background())
			done := make(chan error, 1)
			go func() {
				_, err := f.translator.Translate(spec, signal)
				done <- err
			}()
			<-entered
			cancel(reason)
			expectSame(t, <-done, reason)
		})
	}
}

func TestAppliesDeadlineWhileProviderLeavesResponseUnfinished(t *testing.T) {
	f := fixture(t, holdOpen(nil), map[string]any{"timeoutMs": 40.0})
	_, err := f.translator.Translate(mustResolve(t, f.translator, TranslationRequest{Text: "hello", TargetLanguage: "zh"}), nil)
	expectCode(t, err, CodeTimeout, "bing translation timed out after 40ms")
	if translation, _ := AsTranslationError(err); translation.Name() != "TranslationError" {
		t.Fatal(translation.Name())
	}
}

func TestUnloadsServiceAfterAbortingAndJoiningAcceptedTranslations(t *testing.T) {
	entered := make(chan struct{}, 1)
	f := fixture(t, holdOpen(entered), nil)
	spec := mustResolve(t, f.translator, TranslationRequest{Text: "hello", TargetLanguage: "zh"})
	done := make(chan error, 1)
	go func() {
		_, err := f.translator.Translate(spec, nil)
		done <- err
	}()
	<-entered
	if err := f.fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	f.root.WhenIdle()
	select {
	case err := <-done:
		if err == nil || err.Error() != "Translator service disposed" {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pending translation did not settle")
	}
	if _, ok := cordis.Get(f.root, Key); ok {
		t.Fatal("translator still provided")
	}
	if _, err := f.translator.Resolve(TranslationRequest{Text: "hello", TargetLanguage: "zh"}); err == nil || err.Error() != "Translator service disposed" {
		t.Fatal(err)
	}
	if _, err := f.translator.Translate(spec, nil); err == nil || err.Error() != "Translator service disposed" {
		t.Fatal(err)
	}
}

func TestValidatesEndpointURLsAndNumericalLimitsBeforeActivation(t *testing.T) {
	config, err := ResolveConfig(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if config.Provider != "bing" || config.MaxTextChars != 4000 || config.TimeoutMs != 10000 ||
		config.GoogleEndpoint != "https://translate.googleapis.com/translate_a/single" ||
		config.BingEndpoint != "https://edge.microsoft.com/translate/translatetext" {
		t.Fatalf("%+v", config)
	}
	for _, endpoint := range []string{"not a URL", "ftp://provider.invalid/", "https://user:password@provider.invalid/", "https://provider.invalid/#fragment"} {
		if _, err := ResolveConfig(map[string]any{"googleEndpoint": endpoint}); err == nil {
			t.Fatalf("accepted %q", endpoint)
		}
	}
	for _, field := range []string{"timeoutMs", "maxTextChars", "maxResponseBytes"} {
		if _, err := ResolveConfig(map[string]any{field: 0.0}); err == nil {
			t.Fatalf("accepted %s 0", field)
		}
	}
	if _, err := ResolveConfig(map[string]any{"provider": "other"}); err == nil {
		t.Fatal("accepted provider other")
	}
	if _, err := ResolveConfig(map[string]any{"maxTextChars": 1.0}); err == nil {
		t.Fatal("accepted maxTextChars 1")
	}
}

// fixtureComposition is DSH tests/fixtures/cordis.yml.
const fixtureComposition = `- id: translator
  name: cordis:translator
  config:
    bingEndpoint: TRANSLATION_ENDPOINT
`

func TestBootsRealLoaderCompositionAndTranslates(t *testing.T) {
	f := fixture(t, func(w http.ResponseWriter, _ *http.Request, _ string) { writeJSON(w, bingPayload) }, nil)
	dir := t.TempDir()
	path := filepath.Join(dir, "cordis.yml")
	if err := os.WriteFile(path, []byte(strings.Replace(fixtureComposition, "TRANSLATION_ENDPOINT", f.config.BingEndpoint, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	l, _, err := loader.Start(root, loader.Options{BaseDir: dir,
		Builtins: map[string]registry.Factory{"translator": func() cordis.Plugin { return &Plugin{} }},
		Lookup:   func(string) (registry.Factory, bool) { return nil, false }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appboot.MountRootInclude(l, path, nil); err != nil {
		t.Fatal(err)
	}
	root.WhenIdle()
	translator, ok := cordis.Get(root, Key)
	if !ok {
		t.Fatal("translator not provided")
	}
	if mustResolve(t, translator, TranslationRequest{Text: "Hello world.", TargetLanguage: "zh"}).Provider != "bing" {
		t.Fatal("provider")
	}
	if got := mustTranslate(t, translator, mustResolve(t, translator, TranslationRequest{Text: "Hello world.", TargetLanguage: "zh"})); got != "你好，世界。" {
		t.Fatal(got)
	}
	requests := f.requests.all()
	if len(requests) != 1 || requests[0].method != "POST" || requests[0].url.Query().Get("to") != "zh-Hans" {
		t.Fatalf("%+v", requests)
	}
	var body []string
	if err := json.Unmarshal([]byte(requests[0].body), &body); err != nil || !reflect.DeepEqual(body, []string{"Hello world."}) {
		t.Fatal(requests[0].body)
	}
}
