// Port of DSH packages/experimental/liveshare-protocol/src/viewer-carrier.ts.
//
// The viewer page carrier: the script the Relay places at the top of the
// owner's served index document. It installs the page's Connection transport
// over the Relay read channel and names the share the page presents.
//
// The carrier runs in the browser from its own source text, so DSH builds the
// script as `(${installViewerCarrier.toString()})(${argument});`. Go cannot
// return the source text of a JavaScript function it does not contain, so the
// published build's own function text is embedded verbatim as the data asset
// viewer_carrier_install.js (PARITY "偏差"): the bytes the Relay serves are the
// bytes the shipped DSH build serves.

package liveshareprotocol

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"strconv"
	"strings"
)

// ViewerGlobal is the page global naming the share one viewer page presents
// (DSH LIVESHARE_VIEWER_GLOBAL).
const ViewerGlobal = "__DSH_LIVESHARE_VIEWER__"

//go:embed viewer_carrier_install.js
var installViewerCarrierSource string

// ViewerPageTarget is the share one served viewer page presents.
type ViewerPageTarget struct {
	// BasePath is the public Relay base path every read is posted under; empty
	// at the Relay root.
	BasePath string
	ShareID  string
	// SessionID is the Session the share presents.
	SessionID string
}

// ViewerCarrierOptions are the carrier inputs: the page target plus the page's
// own read budget.
type ViewerCarrierOptions struct {
	ViewerPageTarget
	// ReadTimeoutMS is the longest wait for one Relay answer before the read
	// counts as lost.
	ReadTimeoutMS int64
}

// InstallViewerCarrierSource is the browser function text the served script
// calls (DSH `installViewerCarrier.toString()`).
func InstallViewerCarrierSource() string { return installViewerCarrierSource }

// ViewerCarrierScript builds the classic inline script the Relay places first in
// the served viewer document (DSH viewerCarrierScript).
//
// `<` is escaped so no option value can close the surrounding script element,
// exactly as DSH does; every other byte follows JSON.stringify.
func ViewerCarrierScript(options ViewerCarrierOptions) string {
	argument := string(jsJSONStringify(options))
	argument = strings.ReplaceAll(argument, "<", `\u003c`)
	return "(" + installViewerCarrierSource + ")(" + argument + ");"
}

// jsJSONStringify encodes one carrier option object the way JSON.stringify
// writes the object literal DSH passes: members in this order, no HTML
// escaping, no trailing newline.
func jsJSONStringify(options ViewerCarrierOptions) []byte {
	var out bytes.Buffer
	out.WriteByte('{')
	out.WriteString(`"basePath":`)
	out.Write(encodeJSString(options.BasePath))
	out.WriteString(`,"shareId":`)
	out.Write(encodeJSString(options.ShareID))
	out.WriteString(`,"sessionId":`)
	out.Write(encodeJSString(options.SessionID))
	out.WriteString(`,"readTimeoutMs":`)
	out.WriteString(strconv.FormatInt(options.ReadTimeoutMS, 10))
	out.WriteByte('}')
	return out.Bytes()
}

// encodeJSString is JSON.stringify's string form: no HTML escaping, and the
// same escape set encoding/json uses for control characters and quotes.
func encodeJSString(value string) []byte {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	encoded := bytes.TrimRight(buffer.Bytes(), "\n")
	return encoded
}
