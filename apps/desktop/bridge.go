// The window's capability channel: the page asks the shell for the things a
// browser cannot do, and the shell answers on its own origin, so the Host stays
// the single authority for everything else.
//
// DSH's Electron shell hands the same capabilities to the page through its
// preload globals (`__DSH_DIRECTORY_PICKER__`). ZeoKeel's shell owns the
// document origin, so the globals can be thin promises over this channel: the
// page's `pick()` posts here and the shell opens one native chooser on its own
// window. When a capability is absent the injected global is absent too, and
// the frontend keeps the Remote path it also ships.
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// BridgePath is the shell-owned capability route.
const BridgePath = "/zeokeel-bridge"

// BridgeMethodDirectoryPick asks the shell for one native directory chooser.
const BridgeMethodDirectoryPick = "directory.pick"

// ShellBridge is what the shell can answer; nil fields are capabilities this
// platform or session cannot provide.
type ShellBridge struct {
	// PickDirectory opens one native chooser and returns the chosen absolute
	// path, or nil when the operator cancelled.
	PickDirectory func() (*string, error)
}

// DirectoryPicker reports whether the window offers its own chooser, which is
// what makes the page's directory-picker global worth injecting.
func (b *ShellBridge) DirectoryPicker() bool { return b != nil && b.PickDirectory != nil }

type bridgeRequest struct {
	Method string `json:"method"`
}

type bridgeResponse struct {
	Value *string `json:"value"`
	Error string  `json:"error,omitempty"`
}

// serveBridge answers one capability request from the window. It accepts only
// the shell's own origin (the handler already rejects foreign origins) and only
// POST, because every call has a side effect on the desktop.
func (s *Shell) serveBridge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	write := func(status int, response bridgeResponse) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(response)
	}
	var request bridgeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&request); err != nil {
		write(http.StatusBadRequest, bridgeResponse{Error: "ZeoKeel: malformed bridge request"})
		return
	}
	switch request.Method {
	case BridgeMethodDirectoryPick:
		if !s.bridge.DirectoryPicker() {
			write(http.StatusNotImplemented, bridgeResponse{Error: "ZeoKeel: this window has no directory chooser"})
			return
		}
		picked, err := s.bridge.PickDirectory()
		if err != nil {
			write(http.StatusOK, bridgeResponse{Error: err.Error()})
			return
		}
		write(http.StatusOK, bridgeResponse{Value: picked})
	default:
		write(http.StatusNotFound, bridgeResponse{Error: "ZeoKeel: unknown bridge method " + strings.TrimSpace(request.Method)})
	}
}

// bridgeBootScript is the document row that defines the globals the shipped
// frontend reads. It runs in the head, before any application script, exactly
// where DSH's preload globals land.
//
// Only the globals this window can actually serve are defined: the frontend
// reads each one with `=== void 0` and falls back to its Remote path, so an
// absent capability must stay absent rather than resolve to a rejection.
func bridgeBootScript(bridge *ShellBridge) string {
	if !bridge.DirectoryPicker() {
		return ""
	}
	const path = BridgePath
	return `(function(){` +
		`const call=(method,payload)=>fetch("` + path + `",{method:"POST",credentials:"same-origin",headers:{"Content-Type":"application/json"},body:JSON.stringify({method,...payload})}).then(async response=>{let body={};try{body=await response.json()}catch(_){}if(body.error)throw new Error(body.error);return body.value==null?null:body.value});` +
		`globalThis.__DSH_DIRECTORY_PICKER__={pick:()=>call("` + BridgeMethodDirectoryPick + `",{})};` +
		`})()`
}

// errNoChooser reports a platform without a native chooser; nil from a call
// means the operator cancelled.
var errNoChooser = errors.New("Zeokeel: no directory chooser on this platform")

// nativeDirectoryPicker is the window's chooser: one OS directory dialog,
// modal to the main window. It returns nil when the operator cancels, and an
// error only when the toolkit cannot show a dialog at all.
//
// The call is marshalled onto the toolkit's main thread by Wails, so it is safe
// from the bridge handler's goroutine; the window stays responsive because the
// dialog runs in its own modal loop.
func nativeDirectoryPicker(app *application.App) func() (*string, error) {
	return func() (*string, error) {
		if app == nil {
			return nil, errNoChooser
		}
		chosen, err := app.Dialog.OpenFile().
			SetTitle(ProductName).
			CanChooseDirectories(true).
			CanChooseFiles(false).
			CanCreateDirectories(true).
			PromptForSingleSelection()
		if err != nil {
			return nil, err
		}
		if chosen == "" {
			// The operator cancelled: the page treats nil as "no choice".
			return nil, nil
		}
		return &chosen, nil
	}
}
