// Port of DSH packages/client/connection/tests/binary-rpc.host.spec.ts (Host
// framing). DSH drives the Host through its browser RPC client
// (src/client/rpc.ts, not ported); these tests decode the multipart framing
// with mime/multipart instead and check the wire shape the client consumes.
// The client-parser rejection cases are browser-only (see PARITY.md).

package connection

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/host/webserver"
)

// binaryReply is one decoded multipart RPC response.
type binaryReply struct {
	metadata string
	parts    map[string][]byte
	order    []string
	headers  map[string]textprotoHeader
}

type textprotoHeader = map[string][]string

func decodeMultipart(t *testing.T, contentType string, body []byte) binaryReply {
	t.Helper()
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "multipart/form-data" {
		t.Fatalf("content type %q", contentType)
	}
	if !regexp.MustCompile(`^----formdata-undici-0\d{11}$`).MatchString(params["boundary"]) {
		t.Fatalf("boundary %q", params["boundary"])
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	reply := binaryReply{parts: map[string][]byte{}, headers: map[string]textprotoHeader{}}
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(part)
		name := part.FormName()
		reply.order = append(reply.order, name)
		reply.headers[name] = textprotoHeader(part.Header)
		if name == "metadata" {
			reply.metadata = string(data)
		} else {
			reply.parts[name] = data
		}
	}
	return reply
}

func rpcFixture(t *testing.T) (cordis.Context, *HostConnectionService) {
	t.Helper()
	root, connection, _ := fetchMounted(t)
	return root, connection
}

func callShared(t *testing.T, connection *HostConnectionService) *Response {
	t.Helper()
	request := fetchRequest(t, "POST", "http://host/api/fixture/read", `{"type":"client-request","rpcId":"fixture","method":"fixture/read","payload":{"args":{}}}`)
	request.Header.Set("Content-Type", "application/json")
	return ok[*Response](t)(connection.CreateSharedFetchHandler(APIPath).Fetch(request, connection.BrowserPeer()))
}

func TestBinaryRPCPreservesCompressionThroughBridge(t *testing.T) {
	for _, compression := range []string{"gzip", "none"} {
		t.Run(compression, func(t *testing.T) {
			root := newRoot(t)
			plugin(t, root, webserver.Plugin{}, map[string]any{"host": "127.0.0.1", "port": 0, "compression": compression})
			plugin(t, root, funcPlugin{apply: func(owner cordis.Context) error {
				if _, err := NewConnectionAuthentication(owner); err != nil {
					return err
				}
				_, err := NewHostConnectionService(owner, nil)
				return err
			}}, nil)
			connection, _ := root.Get(Key)
			server, _ := root.Get(webserver.Key)
			data := bytes.Repeat([]byte{65}, 1024*1024)
			copy(data, []byte{0, 128, 255})
			ok[func()](t)(connection.InterceptRPC(root, APIPath, func(endpoint string) bool { return endpoint == "fixture/read" },
				func(string, json.RawMessage, context.Context, PeerScope) (ConnectionRpcHandlerResult, error) {
					result := Success(map[string]any{"data": nil, "bytes": len(data)})
					result.Attachments = []ConnectionRpcAttachment{{Path: []any{"data"}, Bytes: data}}
					return result, nil
				}))
			handler := connection.CreateSharedFetchHandler(APIPath)
			ok[func()](t)(server.Register(webserver.WebRoute{Kind: webserver.RoutePrefix, Path: APIPath, Auth: webserver.AuthAnonymous,
				Handler: func(w http.ResponseWriter, r *http.Request, _ webserver.PeerScope) error {
					return Bridge(w, r, handler, connection.BrowserPeer(), 0)
				}}))
			port, _ := server.Port()
			request, _ := http.NewRequest("POST", "http://127.0.0.1:"+strconv.Itoa(port)+"/api/fixture/read",
				strings.NewReader(`{"type":"client-request","rpcId":"r1","method":"fixture/read","payload":{}}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept-Encoding", "gzip")
			response, err := (&http.Client{Transport: &http.Transport{DisableCompression: true}}).Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			raw, _ := io.ReadAll(response.Body)
			body := raw
			encoding := response.Header.Get("Content-Encoding")
			if encoding == "gzip" {
				zr, err := gzip.NewReader(bytes.NewReader(raw))
				if err != nil {
					t.Fatal(err)
				}
				body, _ = io.ReadAll(zr)
			}
			reply := decodeMultipart(t, response.Header.Get("Content-Type"), body)
			if reply.metadata != `{"type":"server-response","rpcId":"r1","result":{"ok":true,"value":{"bytes":1048576,"data":null}},"attachments":[{"path":["data"],"codec":"bytes","part":"bytes-0"}]}` {
				t.Fatalf("metadata %s", reply.metadata)
			}
			if !bytes.Equal(reply.parts["bytes-0"], data) {
				t.Fatal("attachment bytes differ")
			}
			if compression == "gzip" {
				if encoding != "gzip" || len(raw) >= len(data)/10 {
					t.Fatalf("encoding %q transferred %d", encoding, len(raw))
				}
			} else if encoding != "" || len(raw) <= len(data) {
				t.Fatalf("encoding %q transferred %d", encoding, len(raw))
			}
		})
	}
}

func TestBinaryRPCFramesBytesWhileJSONResultsAndErrorsStayJSON(t *testing.T) {
	root, connection := rpcFixture(t)
	var next ConnectionRpcHandlerResult
	ok[func()](t)(connection.InterceptRPC(root, APIPath, func(endpoint string) bool { return endpoint == "fixture/read" },
		func(string, json.RawMessage, context.Context, PeerScope) (ConnectionRpcHandlerResult, error) {
			return next, nil
		}))
	for index, data := range [][]byte{{0, 128, 255}, {255, 255, 255}, {}} {
		next = Success(map[string]any{"data": nil, "offset": 7 * boolInt(index == 0), "eof": index != 0, "bytes": len(data)})
		next.Attachments = []ConnectionRpcAttachment{{Path: []any{"data"}, Bytes: data}}
		response := callShared(t, connection)
		reply := decodeMultipart(t, response.Header.Get("Content-Type"), []byte(readBody(t, response)))
		if !bytes.Equal(reply.parts["bytes-0"], data) || !strings.HasSuffix(reply.metadata, `"attachments":[{"path":["data"],"codec":"bytes","part":"bytes-0"}]}`) {
			t.Fatalf("case %d: %s", index, reply.metadata)
		}
		if strings.Join(reply.order, ",") != "bytes-0,metadata" {
			t.Fatalf("part order %v", reply.order)
		}
		disposition := reply.headers["bytes-0"]["Content-Disposition"][0]
		if disposition != `form-data; name="bytes-0"; filename="blob"` || reply.headers["bytes-0"]["Content-Type"][0] != "application/octet-stream" {
			t.Fatalf("part headers %v", reply.headers["bytes-0"])
		}
	}
	for _, c := range []struct {
		sent ConnectionRpcHandlerResult
		want string
	}{
		{Success(map[string]any{"data": "AID/", "encoding": "base64"}), `{"ok":true,"value":{"data":"AID/","encoding":"base64"}}`},
		{Success(map[string]any{"count": 4}), `{"ok":true,"value":{"count":4}}`},
		{Success(JSONNull), `{"ok":true,"value":null}`},
		{Success("plain"), `{"ok":true,"value":"plain"}`},
		{Failure(ConnectionRpcFailure{Code: "fixture/denied", Message: "denied", Details: map[string]any{"path": "private"}}), `{"ok":false,"error":{"code":"fixture/denied","message":"denied","details":{"path":"private"}}}`},
	} {
		next = c.sent
		response := callShared(t, connection)
		body := readBody(t, response)
		if response.Header.Get("Content-Type") != "application/json" || body != `{"type":"server-response","rpcId":"fixture","result":`+c.want+`}` {
			t.Fatalf("got %q %s", response.Header.Get("Content-Type"), body)
		}
	}
}

func TestBinaryRPCFramesProjectedAndNestedAttachments(t *testing.T) {
	root, connection := rpcFixture(t)
	var next ConnectionRpcHandlerResult
	ok[func()](t)(connection.InterceptRPC(root, APIPath, func(string) bool { return true },
		func(string, json.RawMessage, context.Context, PeerScope) (ConnectionRpcHandlerResult, error) {
			return next, nil
		}))
	data := []byte{0, 128, 255}
	next = Success(json.RawMessage(`{"files":[{"name":"a.png","content":null},{"name":"b.png","content":null},{"name":"empty"}],"dots./[]":[null,null,[null]],"metadata":{"attachments":{"content":null}},"__proto__":null,"constructor":null}`))
	next.Attachments = []ConnectionRpcAttachment{
		{Path: []any{"files", 0, "content"}, Bytes: data},
		{Path: []any{"files", 1, "content"}, Bytes: []byte{2, 3}},
		{Path: []any{"dots./[]", 0}, Bytes: []byte{}},
		{Path: []any{"dots./[]", 2, 0}, Bytes: data},
		{Path: []any{"metadata", "attachments", "content"}, Bytes: data},
		{Path: []any{"__proto__"}, Bytes: data},
	}
	response := callShared(t, connection)
	reply := decodeMultipart(t, response.Header.Get("Content-Type"), []byte(readBody(t, response)))
	wantTable := `"attachments":[{"path":["files",0,"content"],"codec":"bytes","part":"bytes-0"},{"path":["files",1,"content"],"codec":"bytes","part":"bytes-1"},{"path":["dots./[]",0],"codec":"bytes","part":"bytes-2"},{"path":["dots./[]",2,0],"codec":"bytes","part":"bytes-3"},{"path":["metadata","attachments","content"],"codec":"bytes","part":"bytes-4"},{"path":["__proto__"],"codec":"bytes","part":"bytes-5"}]}`
	if !strings.HasSuffix(reply.metadata, wantTable) || len(reply.parts) != 6 || !bytes.Equal(reply.parts["bytes-1"], []byte{2, 3}) || len(reply.parts["bytes-2"]) != 0 {
		t.Fatalf("metadata %s", reply.metadata)
	}
	// Root attachment: the empty path replaces the whole value.
	next = Success(JSONNull)
	next.Attachments = []ConnectionRpcAttachment{{Path: []any{}, Bytes: data}}
	response = callShared(t, connection)
	reply = decodeMultipart(t, response.Header.Get("Content-Type"), []byte(readBody(t, response)))
	if reply.metadata != `{"type":"server-response","rpcId":"fixture","result":{"ok":true,"value":null},"attachments":[{"path":[],"codec":"bytes","part":"bytes-0"}]}` {
		t.Fatalf("root %s", reply.metadata)
	}
	next = Success(json.RawMessage(`[null,[null]]`))
	next.Attachments = []ConnectionRpcAttachment{{Path: []any{0}, Bytes: data}, {Path: []any{1, 0}, Bytes: data}}
	response = callShared(t, connection)
	reply = decodeMultipart(t, response.Header.Get("Content-Type"), []byte(readBody(t, response)))
	if !strings.Contains(reply.metadata, `"value":[null,[null]]},"attachments":[{"path":[0],`) {
		t.Fatalf("array %s", reply.metadata)
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
