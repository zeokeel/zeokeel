// Behaviour of the ported CDP domain adapters over the real WebSocket
// endpoint: DOM over the Cordis tree, Runtime over a Client realm connected
// through Client ingest, and the Network projection fed by Client fetch
// observations.

package inspector

import (
	"context"
	"encoding/base64"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	cordis "github.com/zeokeel/zeokeel-kernel"

	sessionformat "github.com/zeokeel/zeokeel/packages/session/session-format"
)

func testCollectorRoot(t *testing.T) *cordis.Context {
	t.Helper()
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, name := range []string{"alpha", "beta"} {
		if fiber, err := root.Plugin(&testPlugin{name: name}, nil); err != nil || fiber.State() != cordis.Active {
			t.Fatalf("%s: %v", name, err)
		}
	}
	return &root
}

func dialCdp(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	connection, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.CloseNow() })
	return connection
}

func dialIngest(t *testing.T, endpoint string, token string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	connection, response, err := websocket.Dial(ctx, endpoint,
		&websocket.DialOptions{Subprotocols: []string{token}})
	if err != nil {
		status := 0
		if response != nil {
			status = response.StatusCode
		}
		t.Fatalf("ingest dial: %v (status %d)", err, status)
	}
	t.Cleanup(func() { _ = connection.CloseNow() })
	return connection
}

func writeJSON(t *testing.T, connection *websocket.Conn, payload string) {
	t.Helper()
	if err := tryWriteJSON(connection, payload); err != nil {
		t.Fatal(err)
	}
}

// tryWriteJSON writes one payload and reports transport failures so a caller
// can accept "the server closed the socket mid-write" as the rejection itself.
func tryWriteJSON(connection *websocket.Conn, payload string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return connection.Write(ctx, websocket.MessageText, []byte(payload))
}

func readFrame(t *testing.T, connection *websocket.Conn) *sessionformat.Object {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := connection.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	value, err := sessionformat.ParseJSON(data)
	if err != nil {
		t.Fatalf("parse %s: %v", data, err)
	}
	object, ok := plainObject(value)
	if !ok {
		t.Fatalf("frame is not an object: %s", data)
	}
	return object
}

// cdpCall sends one CDP request and returns its response, skipping the
// intermediate notifications a domain may push.
func cdpCall(t *testing.T, connection *websocket.Conn, id int, method string, params string) *sessionformat.Object {
	t.Helper()
	payload := `{"id":` + itoa(id) + `,"method":"` + method + `"`
	if params != "" {
		payload += `,"params":` + params
	}
	payload += `}`
	writeJSON(t, connection, payload)
	for {
		frame := readFrame(t, connection)
		if _, isEvent := frame.Get("method"); isEvent {
			continue
		}
		if responseID, _ := frame.Get("id"); responseID != float64(id) {
			continue
		}
		return frame
	}
}

func itoa(value int) string {
	return sessionformat.Stringify(float64(value))
}

func hasField(object *sessionformat.Object, key string) bool {
	_, present := object.Get(key)
	return present
}

func objectField(t *testing.T, object *sessionformat.Object, key string) *sessionformat.Object {
	t.Helper()
	value, _ := object.Get(key)
	field, ok := plainObject(value)
	if !ok {
		t.Fatalf("%s is not an object: %s", key, sessionformat.Stringify(object))
	}
	return field
}

func findDomNode(node *sessionformat.Object, name string, depth int) *sessionformat.Object {
	if depth <= 0 || node == nil {
		return nil
	}
	if localName, _ := node.Get("localName"); localName == name {
		return node
	}
	children, _ := node.At("children").([]any)
	for _, child := range children {
		childObject, ok := plainObject(child)
		if !ok {
			continue
		}
		if found := findDomNode(childObject, name, depth-1); found != nil {
			return found
		}
	}
	return nil
}

func TestCdpDomServesTheCordisTreeOverWebSocket(t *testing.T) {
	root := testCollectorRoot(t)
	disabled := false
	handle, err := StartInspector(&InspectorOptions{Port: intPointer(0), CaptureFetch: &disabled})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = handle.Close() })
	PublishCordisTree(*root, handle.Source, CordisTreeLimits{
		MaxNodes: 2_048,
		MaxBytes: MaxStatePayloadBytes(DefaultMaxSourceFrameBytes),
	})
	waitForTree(t, NewService(handle.Source.Connection()).Cordis(), 5*time.Second)

	connection := dialCdp(t, handle.Endpoint.WebSocketDebuggerURL)
	if reply := cdpCall(t, connection, 1, "DOM.enable", ""); hasField(reply, "error") {
		t.Fatalf("DOM.enable = %s", sessionformat.Stringify(reply))
	}
	reply := cdpCall(t, connection, 2, "DOM.getDocument", `{"depth":-1}`)
	if hasField(reply, "error") {
		t.Fatalf("DOM.getDocument = %s", sessionformat.Stringify(reply))
	}
	document := objectField(t, objectField(t, reply, "result"), "root")
	if nodeName, _ := document.Get("nodeName"); nodeName != "#document" {
		t.Fatalf("document = %s", sessionformat.Stringify(document))
	}
	if host := findDomNode(document, "host", 6); host == nil {
		t.Fatalf("no host node: %s", sessionformat.Stringify(document))
	}
	fiber := findDomNode(document, "fiber", 8)
	if fiber == nil {
		t.Fatalf("no fiber node: %s", sessionformat.Stringify(document))
	}
	attributes := mustList(fiber.At("attributes"))
	if len(attributes) != 2 || attributes[0] != "uid" {
		t.Fatalf("fiber attributes = %v", attributes)
	}

	search := cdpCall(t, connection, 3, "DOM.performSearch", `{"query":"fiber"}`)
	if hasField(search, "error") {
		t.Fatalf("DOM.performSearch = %s", sessionformat.Stringify(search))
	}
	searchResult := objectField(t, search, "result")
	count, _ := searchResult.Get("resultCount")
	if number, _ := count.(float64); number < 2 {
		t.Fatalf("resultCount = %v", count)
	}
	searchID, _ := searchResult.Get("searchId")
	results := cdpCall(t, connection, 4, "DOM.getSearchResults",
		`{"searchId":"`+searchID.(string)+`","fromIndex":0,"toIndex":1}`)
	nodeIDs := mustList(objectField(t, results, "result").At("nodeIds"))
	if len(nodeIDs) != 1 {
		t.Fatalf("nodeIds = %v", nodeIDs)
	}

	// Mutating DOM commands are refused by the read-only projection.
	readOnly := cdpCall(t, connection, 5, "DOM.setAttributeValue",
		`{"nodeId":`+sessionformat.Stringify(nodeIDs[0])+`,"name":"uid","value":"9"}`)
	if errorValue := readOnly.At("error"); errorValue == nil ||
		!strings.Contains(sessionformat.Stringify(errorValue), "Cordis DOM projection is read-only") {
		t.Fatalf("read-only error = %s", sessionformat.Stringify(readOnly))
	}
}

func TestCdpRuntimeRoundTripWithClientRealm(t *testing.T) {
	disabled := false
	handle, err := StartInspector(&InspectorOptions{Port: intPointer(0), CaptureFetch: &disabled})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = handle.Close() })

	ingest := dialIngest(t, handle.Endpoint.Client.Endpoint, handle.Endpoint.Client.Protocol)
	writeJSON(t, ingest, `{"v":0,"t":"source/open","source":{"sourceId":"client-1",`+
		`"generation":"generation-1","kind":"client","label":"Browser Client","timeOriginMs":1,`+
		`"capabilities":[{"type":"client-runtime","origin":"https://page.test"}]},`+
		`"topics":["*"]}`)
	accepted := readFrame(t, ingest)
	if discriminant, _ := accepted.Get("t"); discriminant != "source/accepted" {
		t.Fatalf("accepted = %s", sessionformat.Stringify(accepted))
	}

	connection := dialCdp(t, handle.Endpoint.WebSocketDebuggerURL)
	enable := cdpCall(t, connection, 1, "Runtime.enable", "")
	if hasField(enable, "error") {
		t.Fatalf("Runtime.enable = %s", sessionformat.Stringify(enable))
	}
	evaluate := `{"expression":"1+1","contextId":-1}`
	writeJSON(t, connection, `{"id":2,"method":"Runtime.evaluate","params":`+evaluate+`}`)

	request := readFrame(t, ingest)
	if discriminant, _ := request.Get("t"); discriminant != "client-runtime/request" {
		t.Fatalf("worker request = %s", sessionformat.Stringify(request))
	}
	requestID, _ := request.Get("requestId")
	sessionID, _ := request.Get("sessionId")
	if requestID == "" || sessionID == "" {
		t.Fatalf("request identity = %s", sessionformat.Stringify(request))
	}
	writeJSON(t, ingest, `{"v":0,"t":"client-runtime/response","sourceId":"client-1",`+
		`"generation":"generation-1","sessionId":"`+sessionID.(string)+`",`+
		`"requestId":"`+requestID.(string)+`","outcome":{"ok":true,"result":{"op":"evaluate",`+
		`"completion":{"result":{"descriptor":{"type":"number","value":2}}}}}}`)
	acknowledged := readFrame(t, ingest)
	if discriminant, _ := acknowledged.Get("t"); discriminant != "client-runtime/response-acknowledged" {
		t.Fatalf("acknowledgement = %s", sessionformat.Stringify(acknowledged))
	}

	var response *sessionformat.Object
	for {
		frame := readFrame(t, connection)
		if _, isEvent := frame.Get("method"); isEvent {
			continue
		}
		response = frame
		break
	}
	result := objectField(t, response, "result")
	remote := objectField(t, result, "result")
	if remote.At("value") != float64(2) || remote.At("type") != "number" {
		t.Fatalf("evaluate result = %s", sessionformat.Stringify(response))
	}
}

func TestCdpNetworkProjectionFromClientFetchObservations(t *testing.T) {
	disabled := false
	handle, err := StartInspector(&InspectorOptions{Port: intPointer(0), CaptureFetch: &disabled})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = handle.Close() })

	ingest := dialIngest(t, handle.Endpoint.Client.Endpoint, handle.Endpoint.Client.Protocol)
	writeJSON(t, ingest, `{"v":0,"t":"source/open","source":{"sourceId":"client-1",`+
		`"generation":"generation-1","kind":"client","label":"Browser Client","timeOriginMs":1,`+
		`"capabilities":[]},"topics":["fetch/start","fetch/response","fetch/response-body-chunk","fetch/end"]}`)
	if accepted := readFrame(t, ingest); accepted.At("t") != "source/accepted" {
		t.Fatalf("accepted = %s", sessionformat.Stringify(accepted))
	}
	body := base64.StdEncoding.EncodeToString([]byte("hello"))
	writeJSON(t, ingest, `{"v":0,"t":"source/append","sourceId":"client-1","generation":"generation-1",`+
		`"firstSequence":1,"droppedBefore":0,"records":[`+
		`{"monotonicMs":10,"topic":"fetch/start","payload":{"requestId":"r1","url":"https://page.test/api",`+
		`"method":"GET","headers":[["accept","application/json"]],"hasBody":false,"wallTimeMs":1700000000000}},`+
		`{"monotonicMs":11,"topic":"fetch/response","payload":{"requestId":"r1","url":"https://page.test/api",`+
		`"status":200,"statusText":"OK","headers":[["content-type","text/plain"]],"mimeType":"text/plain"}},`+
		`{"monotonicMs":12,"topic":"fetch/response-body-chunk","payload":{"requestId":"r1","data":"`+body+`"}},`+
		`{"monotonicMs":13,"topic":"fetch/end","payload":{"requestId":"r1","capturedBytes":5,`+
		`"responseBodyTruncated":false}}]}`)
	if acknowledged := readFrame(t, ingest); acknowledged.At("t") != "source/append-acknowledged" {
		t.Fatalf("acknowledged = %s", sessionformat.Stringify(acknowledged))
	}

	connection := dialCdp(t, handle.Endpoint.WebSocketDebuggerURL)
	writeJSON(t, connection, `{"id":1,"method":"Network.enable"}`)
	// The replayed lifecycle events carry the public request id.
	var requestID string
	seen := map[string]bool{}
	for {
		frame := readFrame(t, connection)
		method, hasMethod := frame.Get("method")
		if !hasMethod {
			if responseID, _ := frame.Get("id"); responseID != float64(1) {
				continue
			}
			if hasField(frame, "error") {
				t.Fatalf("Network.enable = %s", sessionformat.Stringify(frame))
			}
			break
		}
		name, _ := method.(string)
		seen[name] = true
		if name != "Network.responseReceived" {
			continue
		}
		params := objectField(t, frame, "params")
		if value, ok := params.Get("requestId"); ok {
			requestID, _ = value.(string)
		}
	}
	if !seen["Network.requestWillBeSent"] || !seen["Network.loadingFinished"] {
		t.Fatalf("replayed events = %v", seen)
	}
	if requestID != "client-1:generation-1:r1" {
		t.Fatalf("requestId = %q", requestID)
	}
	reply := cdpCall(t, connection, 2, "Network.getResponseBody", `{"requestId":"`+requestID+`"}`)
	result := objectField(t, reply, "result")
	if result.At("body") != body || result.At("base64Encoded") != true {
		t.Fatalf("getResponseBody = %s", sessionformat.Stringify(reply))
	}
	post := cdpCall(t, connection, 3, "Network.getRequestPostData", `{"requestId":"`+requestID+`"}`)
	postResult := objectField(t, post, "result")
	if postResult.At("postData") != "" || postResult.At("dshInspectorTruncated") != false {
		t.Fatalf("getRequestPostData = %s", sessionformat.Stringify(post))
	}
	missing := cdpCall(t, connection, 4, "Network.getResponseBody", `{"requestId":"nope"}`)
	if errorValue := missing.At("error"); sessionformat.Stringify(errorValue) !=
		`{"code":-32000,"message":"No resource with given identifier: nope"}` {
		t.Fatalf("missing request = %s", sessionformat.Stringify(missing))
	}
}

func TestIngestRejectsUnauthorizedAndOverLimitFrames(t *testing.T) {
	disabled := false
	frameBytes := 16_384
	chunkBytes := 256
	maxRecords := 2
	handle, err := StartInspector(&InspectorOptions{
		Port: intPointer(0), CaptureFetch: &disabled,
		MaxSourceFrameBytes: &frameBytes, MaxBodyChunkBytes: &chunkBytes,
		MaxSourceRecordsPerFrame: &maxRecords,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = handle.Close() })

	// An ingest socket without the client token is refused before the upgrade.
	response, err := http.Get(handle.Endpoint.Client.Endpoint)
	if err == nil {
		defer response.Body.Close()
		if response.StatusCode != http.StatusForbidden && response.StatusCode != http.StatusBadRequest {
			t.Fatalf("unauthorized ingest = %d", response.StatusCode)
		}
	}
	ctx, cancelDial := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelDial()
	if _, dialResponse, dialErr := websocket.Dial(ctx, handle.Endpoint.Client.Endpoint, nil); dialErr == nil {
		t.Fatal("ingest upgrade without the client token succeeded")
	} else if dialResponse != nil && dialResponse.StatusCode != http.StatusForbidden {
		t.Fatalf("unauthorized upgrade = %d", dialResponse.StatusCode)
	}

	ingest := dialIngest(t, handle.Endpoint.Client.Endpoint, handle.Endpoint.Client.Protocol)
	writeJSON(t, ingest, `{"v":0,"t":"source/open","source":{"sourceId":"client-1",`+
		`"generation":"generation-1","kind":"client","label":"Browser Client","timeOriginMs":1,`+
		`"capabilities":[]},"topics":["*"]}`)
	if accepted := readFrame(t, ingest); accepted.At("t") != "source/accepted" {
		t.Fatalf("accepted = %s", sessionformat.Stringify(accepted))
	}
	// More records than the negotiated batch limit is rejected in-band.
	writeJSON(t, ingest, `{"v":0,"t":"source/append","sourceId":"client-1","generation":"generation-1",`+
		`"firstSequence":1,"droppedBefore":0,"records":[{"monotonicMs":1,"topic":"fetch/start",`+
		`"payload":{"requestId":"a"}},{"monotonicMs":2,"topic":"fetch/start","payload":{"requestId":"b"}},`+
		`{"monotonicMs":3,"topic":"fetch/start","payload":{"requestId":"c"}}]}`)
	rejected := readFrame(t, ingest)
	if rejected.At("t") != "source/rejected" {
		t.Fatalf("over-limit frame = %s", sessionformat.Stringify(rejected))
	}
	if code, _ := rejected.Get("code"); code != SourceRejectedInvalidFrame {
		t.Fatalf("rejection code = %v", code)
	}
	if message, _ := rejected.Get("message"); !strings.Contains(sessionformat.Stringify(message), "exceeds 2 records") {
		t.Fatalf("rejection message = %v", message)
	}

	// A frame larger than the negotiated WebSocket payload limit is closed by
	// the transport before it reaches the source registry (DSH maxPayload).
	oversized := dialIngest(t, handle.Endpoint.Client.Endpoint, handle.Endpoint.Client.Protocol)
	writeJSON(t, oversized, `{"v":0,"t":"source/open","source":{"sourceId":"client-2",`+
		`"generation":"generation-2","kind":"client","label":"Browser Client","timeOriginMs":1,`+
		`"capabilities":[]},"topics":["*"]}`)
	if accepted := readFrame(t, oversized); accepted.At("t") != "source/accepted" {
		t.Fatalf("accepted = %s", sessionformat.Stringify(accepted))
	}
	huge := strings.Repeat("x", frameBytes*2)
	if writeErr := tryWriteJSON(oversized, `{"v":0,"t":"source/append","sourceId":"client-2",`+
		`"generation":"generation-2","firstSequence":1,"droppedBefore":0,"records":[`+
		`{"monotonicMs":1,"topic":"fetch/start","payload":{"requestId":"`+huge+`"}}]}`); writeErr != nil {
		// The server enforces the payload limit while the frame is still being
		// written, so a reset here is the same rejection.
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, readErr := oversized.Read(ctx)
	if readErr == nil || websocket.CloseStatus(readErr) != websocket.StatusMessageTooBig {
		t.Fatalf("oversized read error = %v", readErr)
	}
}

func TestCdpNativeDomainReportsTheUnavailableTransport(t *testing.T) {
	disabled := false
	handle, err := StartInspector(&InspectorOptions{Port: intPointer(0), CaptureFetch: &disabled})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = handle.Close() })
	connection := dialCdp(t, handle.Endpoint.WebSocketDebuggerURL)
	reply := cdpCall(t, connection, 1, "Profiler.enable", "")
	errorValue := reply.At("error")
	if errorValue == nil ||
		!strings.Contains(sessionformat.Stringify(errorValue), "Host native CDP transport is not available in this build") {
		t.Fatalf("Profiler.enable = %s", sessionformat.Stringify(reply))
	}
	unknown := cdpCall(t, connection, 2, "Nope.method", "")
	if errorValue := unknown.At("error"); errorValue == nil ||
		!strings.Contains(sessionformat.Stringify(errorValue), "Method not found: Nope.method") {
		t.Fatalf("unknown method = %s", sessionformat.Stringify(unknown))
	}
}

func TestMain(m *testing.M) {
	os.Exit(m.Run())
}
