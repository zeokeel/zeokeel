// Port of DSH packages/llm/llm-deepseek/tests/listing.spec.ts (`/models`
// decoding and the listing request lifecycle).

package llmdeepseek

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

func serviceListing() map[string]any {
	return map[string]any{"object": "list", "data": []any{
		map[string]any{"id": "deepseek-flash", "object": "model", "owned_by": "deepseek", "name": "DeepSeek-V4.1-Flash",
			"context_window": 1_048_576, "max_output_tokens": 393_216, "input_modalities": []any{"text", "image"}, "output_modalities": []any{"text"},
			"effort":           map[string]any{"supported_levels": []any{"low", "high", "max"}, "default_level": "high"},
			"api_capabilities": map[string]any{"anthropic_messages": map[string]any{"system_prompt_update": "in-history"}}},
		map[string]any{"id": "deepseek-v4-pro", "object": "model", "owned_by": "deepseek", "name": "DeepSeek-V4-Pro",
			"context_window": 1_048_576, "max_output_tokens": 393_216, "input_modalities": []any{"text"}, "output_modalities": []any{"text"},
			"effort":           map[string]any{"supported_levels": []any{"low", "high", "max"}, "default_level": "high"},
			"api_capabilities": map[string]any{"anthropic_messages": map[string]any{"system_prompt_update": "leading-only"}}},
	}}
}

func parseValue(t *testing.T, value any) (ModelListing, error) {
	t.Helper()
	body, _ := json.Marshal(value)
	return ParseModelListing(body)
}

func onlyRow(t *testing.T, fields map[string]any) ListingEntry {
	t.Helper()
	listing, err := parseValue(t, map[string]any{"data": []any{row(map[string]any{"id": "m"}, fields)}})
	if err != nil {
		t.Fatal(err)
	}
	return listing.Entries[0]
}

func messagesRow(extra map[string]any) map[string]any {
	return row(map[string]any{"api_capabilities": map[string]any{"anthropic_messages": map[string]any{}}}, extra)
}

func TestParseServiceListing(t *testing.T) {
	listing, err := parseValue(t, serviceListing())
	if err != nil {
		t.Fatal(err)
	}
	want := ModelListing{Entries: []ListingEntry{
		{ID: "deepseek-flash", Name: ptr("DeepSeek-V4.1-Flash"), Requirement: ClientRequirement{Kind: "none"}, Capabilities: ListedCapabilities{Usable: true, Facts: ListedFacts{
			InputModalities: []string{"text", "image"}, ContextWindow: ptr(1_048_576.0), MaxOutputTokens: ptr(393_216.0), SystemPromptUpdate: "in-history"}}},
		{ID: "deepseek-v4-pro", Name: ptr("DeepSeek-V4-Pro"), Requirement: ClientRequirement{Kind: "none"}, Capabilities: ListedCapabilities{Usable: true, Facts: ListedFacts{
			InputModalities: []string{"text"}, ContextWindow: ptr(1_048_576.0), MaxOutputTokens: ptr(393_216.0), SystemPromptUpdate: "leading-only"}}},
	}}
	if !reflect.DeepEqual(listing, want) {
		t.Fatalf("%+v", listing)
	}
	listing, _ = parseValue(t, map[string]any{"data": []any{nil, 1, map[string]any{"id": ""}, map[string]any{"id": "a", "name": ""}, map[string]any{"id": "a"}}})
	if listing.Skipped != 4 || len(listing.Entries) != 1 || listing.Entries[0].ID != "a" || listing.Entries[0].Capabilities.Usable {
		t.Fatalf("%+v", listing)
	}
	for _, body := range []any{map[string]any{}, []any{}, nil, map[string]any{"data": map[string]any{}}, map[string]any{"data": []any{}}, map[string]any{"data": []any{map[string]any{"id": ""}}}} {
		if _, err := parseValue(t, body); err == nil || !strings.Contains(err.Error(), "DeepSeek model listing") {
			t.Fatalf("%v: %v", body, err)
		}
	}
}

func TestParseClientRequirementsAndCapabilities(t *testing.T) {
	product := llm.AppIdentityDefault.Product
	for i, c := range []struct {
		requirements any
		want         ClientRequirement
	}{
		{nil, ClientRequirement{Kind: "none"}},
		{map[string]any{"other": map[string]any{"min_version": "9.0.0"}}, ClientRequirement{Kind: "none"}},
		{map[string]any{product: map[string]any{}}, ClientRequirement{Kind: "none"}},
		{map[string]any{product: map[string]any{"min_version": "0.2.0-alpha.1"}}, ClientRequirement{Kind: "min-version", Version: "0.2.0-alpha.1"}},
		{"0.2.0", ClientRequirement{Kind: "invalid"}},
		{map[string]any{product: "0.2.0"}, ClientRequirement{Kind: "invalid"}},
		{map[string]any{product: map[string]any{"min_version": 2}}, ClientRequirement{Kind: "invalid"}},
		{map[string]any{product: map[string]any{"min_version": ""}}, ClientRequirement{Kind: "invalid"}},
	} {
		extra := map[string]any{}
		if c.requirements != nil {
			extra["client_requirements"] = c.requirements
		}
		if got := onlyRow(t, messagesRow(extra)).Requirement; got != c.want {
			t.Fatalf("case %d: %+v", i, got)
		}
	}
	for _, c := range []struct {
		row    map[string]any
		reason string
	}{
		{map[string]any{}, "declares no api_capabilities.anthropic_messages"},
		{map[string]any{"api_capabilities": map[string]any{"anthropic_messages": "yes"}}, "declares no api_capabilities.anthropic_messages"},
		{messagesRow(map[string]any{"output_modalities": []any{"image"}}), "declares no text output"},
		{messagesRow(map[string]any{"output_modalities": "text"}), "declares no text output"},
		{messagesRow(map[string]any{"input_modalities": []any{"audio"}}), "declares no input modality DeepSeek Harness supports"},
		{messagesRow(map[string]any{"input_modalities": "text"}), "declares no input modality DeepSeek Harness supports"},
		{messagesRow(map[string]any{"context_window": 0}), "declares an invalid context_window or max_output_tokens"},
		{messagesRow(map[string]any{"max_output_tokens": 1.5}), "declares an invalid context_window or max_output_tokens"},
	} {
		if got := onlyRow(t, c.row).Capabilities; got.Usable || got.Reason != c.reason {
			t.Fatalf("%v: %+v", c.row, got)
		}
	}
	got := onlyRow(t, map[string]any{"input_modalities": []any{"text", "audio", "text"},
		"api_capabilities": map[string]any{"anthropic_messages": map[string]any{"system_prompt_update": "future-mode"}}}).Capabilities
	if !reflect.DeepEqual(got, ListedCapabilities{Usable: true, Facts: ListedFacts{InputModalities: []string{"text"}, SystemPromptUpdate: "leading-only"}}) {
		t.Fatalf("%+v", got)
	}
	for _, c := range [][2]string{{"addition-only", "addition-only"}, {"in-history", "in-history"}, {"leading-only", "leading-only"}, {"future-mode", "leading-only"}} {
		facts := onlyRow(t, map[string]any{"api_capabilities": map[string]any{"anthropic_messages": map[string]any{"tool_update": c[0]}}}).Capabilities.Facts
		if facts.ToolUpdate != c[1] {
			t.Fatal(c, facts)
		}
	}
	nulls := onlyRow(t, map[string]any{"api_capabilities": map[string]any{"anthropic_messages": map[string]any{"system_prompt_update": nil, "tool_update": nil}}}).Capabilities.Facts
	if nulls.SystemPromptUpdate != "" || nulls.ToolUpdate != "" {
		t.Fatalf("%+v", nulls)
	}
}

func listingServer(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.URL + "/models"
}

func TestRequestModelListing(t *testing.T) {
	var headers http.Header
	url := listingServer(t, func(w http.ResponseWriter, r *http.Request) {
		headers = r.Header.Clone()
		_ = json.NewEncoder(w).Encode(serviceListing())
	})
	listing, err := RequestModelListing(context.Background(), url, map[string]string{"x-dsh-auth-token": "fixture-token"})
	if err != nil || len(listing.Entries) != 2 {
		t.Fatal(listing, err)
	}
	if headers.Get("accept") != "application/json" || headers.Get("x-dsh-auth-token") != "fixture-token" ||
		!strings.Contains(headers.Get("user-agent"), llm.AppIdentityDefault.Product+"/"+llm.AppIdentityDefault.Version) {
		t.Fatal(headers)
	}
	for _, c := range []struct {
		status int
		body   string
		code   string
	}{{401, "Authentication Fails (governor)", "HTTP_401"}, {200, "<html>", "INVALID_RESPONSE"}, {200, `{"data":[]}`, "INVALID_RESPONSE"}} {
		url := listingServer(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		})
		_, err := RequestModelListing(context.Background(), url, map[string]string{})
		wantCode(t, err, c.code)
	}
	redirect := listingServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("location", "http://127.0.0.1:1/models")
		w.WriteHeader(302)
	})
	_, err = RequestModelListing(context.Background(), redirect, map[string]string{})
	wantCode(t, err, "TRANSPORT")
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL + "/models"
	closed.Close()
	_, err = RequestModelListing(context.Background(), closedURL, map[string]string{})
	wantCode(t, err, "TRANSPORT")

	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	hang := listingServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	limit, err := timeout.NewDeadline(context.Background(), 20, ListingTimeout)
	if err != nil {
		t.Fatal(err)
	}
	defer limit.Dispose()
	_, err = RequestModelListing(limit.Signal, hang, map[string]string{})
	wantCode(t, err, "TIMEOUT")
	if err.Error() != "DeepSeek model listing request to "+hang+" timed out after 20 ms" && !strings.Contains(err.Error(), "timed out after 20 ms") {
		t.Fatal(err)
	}
	caller, cancel := context.WithCancel(context.Background())
	go cancel()
	_, err = RequestModelListing(caller, hang, map[string]string{})
	wantCode(t, err, "ABORTED")
}
