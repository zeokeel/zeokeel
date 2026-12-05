// The window's capability channel: the globals the page reads, and the route
// they call.

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func newBridgeShell(t *testing.T, bridge *ShellBridge) *Shell {
	t.Helper()
	upstream, err := url.Parse("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	shell, err := NewShell(ShellOptions{Upstream: upstream, Cookie: "x=1", Bridge: bridge})
	if err != nil {
		t.Fatal(err)
	}
	shell.origin = "http://127.0.0.1:9"
	return shell
}

func TestBridgeServesTheChooserTheWindowOffers(t *testing.T) {
	picked := "/home/operator/project"
	var calls int
	shell := newBridgeShell(t, &ShellBridge{PickDirectory: func() (*string, error) {
		calls++
		return &picked, nil
	}})
	server := httptest.NewServer(shell.Handler())
	defer server.Close()
	response, err := http.Post(server.URL+BridgePath, "application/json",
		strings.NewReader(`{"method":"`+BridgeMethodDirectoryPick+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	var body bridgeResponse
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Error != "" || body.Value == nil || *body.Value != picked || calls != 1 {
		t.Fatalf("body = %+v calls=%d", body, calls)
	}
}

func TestBridgeReportsACancelledChoiceAsNull(t *testing.T) {
	shell := newBridgeShell(t, &ShellBridge{PickDirectory: func() (*string, error) { return nil, nil }})
	server := httptest.NewServer(shell.Handler())
	defer server.Close()
	response, err := http.Post(server.URL+BridgePath, "application/json",
		strings.NewReader(`{"method":"`+BridgeMethodDirectoryPick+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	if strings.TrimSpace(string(raw)) != `{"value":null}` {
		t.Fatalf("body = %q", raw)
	}
}

func TestBridgeRefusesWhatTheWindowCannotDo(t *testing.T) {
	shell := newBridgeShell(t, nil)
	server := httptest.NewServer(shell.Handler())
	defer server.Close()
	response, err := http.Post(server.URL+BridgePath, "application/json",
		strings.NewReader(`{"method":"`+BridgeMethodDirectoryPick+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusNotImplemented {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if got := http.MethodPost; response.Request.Method != got {
		t.Fatalf("method = %s", response.Request.Method)
	}
	// A GET never opens a chooser.
	get, err := http.Get(server.URL + BridgePath)
	if err != nil {
		t.Fatal(err)
	}
	get.Body.Close()
	if get.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d", get.StatusCode)
	}
}

func TestCapabilityGlobalsOnlyDeclareWhatExists(t *testing.T) {
	document := `<html><head><title>x</title></head><body></body></html>`
	without := InjectCapabilityGlobals(document, &ShellBridge{})
	if without != document {
		t.Fatalf("a window without capabilities changed the document: %q", without)
	}
	with := InjectCapabilityGlobals(document, &ShellBridge{PickDirectory: func() (*string, error) { return nil, nil }})
	if !strings.Contains(with, "__DSH_DIRECTORY_PICKER__") || !strings.Contains(with, BridgePath) {
		t.Fatalf("the global was not injected: %q", with)
	}
	if at, head := strings.Index(with, "__DSH_DIRECTORY_PICKER__"), strings.Index(with, "</head>"); at > head {
		t.Fatalf("the global landed after the head: %d > %d", at, head)
	}
}
