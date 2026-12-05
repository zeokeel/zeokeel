// pi-ai 1.7.0 also ships classifier models — the "system one" decision APIs
// (`typesafe-system-one`, `openai-decisions`, Cloudflare Workers AI's
// `cloudflare-workers-ai-system-one`) with their own `classify()` entry point on
// the provider and on the `Models` collection.
//
// This build has no classifier surface, by design and not by omission:
//   - DSH never calls `classify`: the whole of packages/llm/llm-pi-ai (src and
//     tests) mentions it only in prose about classifying error codes, and the
//     harness's LLM seam is a chat/stream seam;
//   - DSH's catalog.ts makes a catalog route out of a *chat* model: a provider
//     whose only models are classifier models (`typesafe`) is not a route, and
//     `getBuiltinModels()` — the source of this build's embedded catalog —
//     returns chat models only, so classifier models never reach the catalog;
//   - consequently no catalog model names a classifier api, and the protocol
//     table registers none of them: a request for one is refused the way DSH
//     refuses an unsupported protocol.
//
// The inventory recorded in the golden (pi-ai's own `getBuiltinClassifierModels`)
// makes that an assertion instead of an assumption: every classifier model
// pi-ai ships, Cloudflare Workers AI's five included, is absent from the served
// catalog and from the protocol table.

package llmpiai

import (
	"net/http"
	"testing"
)

// classifierAPIs are the classifier protocols pi-ai ships.
var classifierAPIs = []string{"typesafe-system-one", "openai-decisions", "cloudflare-workers-ai-system-one"}

func TestBuildServesNoClassifierModels(t *testing.T) {
	golden := loadWireGolden(t)
	if len(golden.ClassifierModels) == 0 {
		t.Fatal("golden records no classifier models: the exclusion check would be vacuous")
	}
	total := 0
	var cloudflare []string
	for _, provider := range golden.ClassifierModels {
		for _, model := range provider.Models {
			total++
			if provider.ID == "cloudflare-workers-ai" {
				cloudflare = append(cloudflare, model.ID)
			}
		}
	}
	if total == 0 {
		t.Fatal("golden records no classifier model entries")
	}
	if len(cloudflare) == 0 {
		t.Fatal("golden records no Cloudflare Workers AI classifier model")
	}

	for _, api := range classifierAPIs {
		if _, ok := piProtocols[api]; ok {
			t.Errorf("protocol %q is registered; this build has no classifier surface", api)
		}
	}

	loadCatalog()
	// A model id may exist as both a chat model and a classifier model in the
	// same provider (openai's gpt-6-luna is both), so the assertion is on the
	// api the catalog dispatches: no served model may name a classifier api.
	classifierSet := map[string]bool{}
	for _, api := range classifierAPIs {
		classifierSet[api] = true
	}
	for _, provider := range catalogList {
		for _, model := range provider.models {
			if classifierSet[model.API] {
				t.Errorf("served model %s/%s names classifier api %q", provider.ID, model.ID, model.API)
			}
		}
	}

	// The provider itself is a catalog route through its chat models, and those
	// do not reach the classifier api.
	workers := catalogProvider("cloudflare-workers-ai")
	if workers == nil {
		t.Fatal("cloudflare-workers-ai is not a catalog route")
	}
	for _, model := range workers.models {
		for _, api := range classifierAPIs {
			if model.API == api {
				t.Errorf("cloudflare-workers-ai chat route %s names classifier api %q", model.ID, api)
			}
		}
	}
}

// TestClassifierAPIRequestsAreRefused pins the shape a caller sees: a request
// that names a classifier api reaches pi-ai's own "no API implementation"
// error, the same refusal DSH gives an unsupported protocol. Both providers
// pi-ai ships classifier models for here — Cloudflare Workers AI and OpenAI —
// are checked against their classifier api.
func TestClassifierAPIRequestsAreRefused(t *testing.T) {
	cases := []struct{ provider, model, api string }{
		{"cloudflare-workers-ai", "@cf/cloudflare/clef", "cloudflare-workers-ai-system-one"},
		{"openai", "gpt-6-luna", "openai-decisions"},
	}
	for _, testCase := range cases {
		catalog := catalogProvider(testCase.provider)
		if catalog == nil {
			t.Fatalf("%s is not a catalog route", testCase.provider)
		}
		if catalog.serves(testCase.api) {
			t.Errorf("the catalog provider serves classifier api %q", testCase.api)
		}
		models := &piModels{
			providers: map[string]*piProvider{testCase.provider: {
				ID: catalog.ID, Name: catalog.Name, Auth: catalog.auth(),
				Models: catalogModels(catalog.ID), Catalog: catalog,
			}},
			credentials: &staticCredentialStore{credential: &piCredential{Type: "api_key", Key: "sk-test"}},
			authContext: &mapAuthContext{values: map[string]string{
				"CLOUDFLARE_ACCOUNT_ID": "acct-1", "CLOUDFLARE_API_KEY": "sk-test",
			}},
			client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("a classifier request must not reach the wire")
				return nil, nil
			})},
		}
		model := &piModel{ID: testCase.model, Provider: testCase.provider, API: testCase.api}
		var events []piEvent
		for event := range models.streamSimple(model, &piContext{}, piStreamOptions{APIKey: strPtr("sk-test")}) {
			events = append(events, event)
		}
		if len(events) != 1 || events[0].Type != "error" {
			t.Fatalf("%s: events = %+v, want one error event", testCase.api, events)
		}
		message := ""
		if events[0].Message != nil && events[0].Message.ErrorMessage != nil {
			message = *events[0].Message.ErrorMessage
		}
		want := "Provider " + testCase.provider + ` has no API implementation for "` + testCase.api + `"`
		if message != want {
			t.Errorf("error = %q, want %q", message, want)
		}
	}
}
