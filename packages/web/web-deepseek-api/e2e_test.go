// Go-only end-to-end test: `web/listProviders` through the real gateway with
// the base profile's web rows, against the DSH reference trace.

package webdeepseekapi

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/gatewaytest"
	deepseekauth "github.com/zeokeel/zeokeel/packages/account/deepseek-auth"
	"github.com/zeokeel/zeokeel/packages/boot/cmdline"
	"github.com/zeokeel/zeokeel/packages/web/web"
	webfetchhttp "github.com/zeokeel/zeokeel/packages/web/web-fetch-http"
	websearchdeepseek "github.com/zeokeel/zeokeel/packages/web/web-search-deepseek"
)

// traceListProviders is the value of the first web/listProviders response in
// the DSH reference trace (an empty home), re-serialized compactly.
func traceListProviders(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../../testdata/dsh/boot-empty-home.ndjson")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, `"/api/web/listProviders"`) {
			continue
		}
		var record struct {
			ResBody struct {
				Result struct {
					Value json.RawMessage `json:"value"`
				} `json:"result"`
			} `json:"resBody"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		// The trace line is compact, so the value is verbatim.
		return string(record.ResBody.Result.Value)
	}
	t.Fatal("no web/listProviders in the trace")
	return ""
}

func TestE2EListProvidersMatchesTrace(t *testing.T) {
	os.Unsetenv("ZEOKEEL_WEB_SEARCH_PROVIDER")
	os.Unsetenv("ZEOKEEL_WEB_FETCH_PROVIDER")
	// The base profile's rows, in its order, under a launcher whose startup
	// commits after the boot pass.
	ready := &readySignal{}
	h := gatewaytest.Compose(t,
		gatewaytest.Step{Plugin: provideReady{ready}},
		gatewaytest.Step{Plugin: &web.Plugin{}, Config: map[string]any{}},
		gatewaytest.Step{Plugin: deepseekauth.Plugin{}},
		gatewaytest.Step{Plugin: &websearchdeepseek.Plugin{}, Config: map[string]any{"apiKeyEnv": "DEEPSEEK_API_KEY"}},
		gatewaytest.Step{Plugin: &Plugin{}, Config: map[string]any{}},
		gatewaytest.Step{Plugin: &webfetchhttp.Plugin{}, Config: map[string]any{}},
	)
	ready.commit()
	status, body := h.Call(t, "web/listProviders", `{}`)
	if want := gatewaytest.Value(traceListProviders(t)); status != 200 || body != want {
		t.Fatalf("%d %s\nwant %s", status, body, want)
	}
}

// readySignal is a launcher's startup signal (apps/cli appReady).
type readySignal struct {
	mu        sync.Mutex
	committed bool
	listeners []func()
}

func (r *readySignal) OnReady(listener func()) func() {
	r.mu.Lock()
	if r.committed {
		r.mu.Unlock()
		listener()
		return func() {}
	}
	r.listeners = append(r.listeners, listener)
	r.mu.Unlock()
	return func() {}
}

func (r *readySignal) commit() {
	r.mu.Lock()
	r.committed = true
	listeners := r.listeners
	r.listeners = nil
	r.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

// provideReady provides `appReady`.
type provideReady struct{ ready *readySignal }

func (provideReady) Name() string { return "app-ready" }
func (p provideReady) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := ctx.Provide(cmdline.AppReadyKey, cmdline.AppReady(p.ready))
	return err
}
