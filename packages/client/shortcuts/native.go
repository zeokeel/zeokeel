// Port of DSH packages/client/shortcuts/src/native.ts.
//
// Trusted product-window input exchanged with the Desktop top-frame preload.

package shortcuts

import "encoding/json"

// Desktop input kinds.
const (
	InputMenu     = "menu"
	InputKeyboard = "keyboard"
	InputIframe   = "iframe"
	InputWebview  = "webview"
)

// DesktopShortcutInput is native input carrying the accepted configuration
// identity; frame names identify the focused iframe or browser guest
// embedding element. A `menu` input carries CommandID; the keyboard kinds
// carry the key fields.
type DesktopShortcutInput struct {
	Revision   ShortcutRevision  `json:"revision"`
	Kind       string            `json:"kind"`
	CommandID  ShortcutCommandID `json:"commandId,omitempty"`
	FrameName  string            `json:"frameName,omitempty"`
	Code       string            `json:"code,omitempty"`
	SecondCode string            `json:"secondCode,omitempty"`
	Control    bool              `json:"control,omitempty"`
	Alt        bool              `json:"alt,omitempty"`
	Shift      bool              `json:"shift,omitempty"`
	Meta       bool              `json:"meta,omitempty"`
	Repeat     bool              `json:"repeat,omitempty"`
}

// DesktopKeyboardAPI is the window-scoped capability exposed only to the
// product main frame.
type DesktopKeyboardAPI interface {
	// Subscribe to verified native input; returns the listener disposer.
	Subscribe(listener func(DesktopShortcutInput)) (unsubscribe func())
	// CloseWindow closes the owning window if its configuration is still current.
	CloseWindow(revision ShortcutRevision) error
}

// MarshalJSON writes the variant DSH declares for Kind: a menu input carries
// only its command, keyboard inputs every key field.
func (input DesktopShortcutInput) MarshalJSON() ([]byte, error) {
	if input.Kind == InputMenu {
		return json.Marshal(struct {
			Revision  ShortcutRevision  `json:"revision"`
			Kind      string            `json:"kind"`
			CommandID ShortcutCommandID `json:"commandId"`
		}{input.Revision, input.Kind, input.CommandID})
	}
	return json.Marshal(struct {
		Revision   ShortcutRevision `json:"revision"`
		Kind       string           `json:"kind"`
		FrameName  string           `json:"frameName"`
		Code       string           `json:"code"`
		SecondCode string           `json:"secondCode,omitempty"`
		Control    bool             `json:"control"`
		Alt        bool             `json:"alt"`
		Shift      bool             `json:"shift"`
		Meta       bool             `json:"meta"`
		Repeat     bool             `json:"repeat"`
	}{input.Revision, input.Kind, input.FrameName, input.Code, input.SecondCode,
		input.Control, input.Alt, input.Shift, input.Meta, input.Repeat})
}
