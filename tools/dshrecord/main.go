// Command dshrecord 是契约录制代理：挡在一个宿主（DSH 参考实现或 ZeoKeel）前面，
// 把浏览器与宿主之间的 HTTP 交换和 WebSocket 帧按发生顺序写成 NDJSON。
//
//	go run ./tools/dshrecord -upstream http://127.0.0.1:3111 -listen 127.0.0.1:3200 -out trace.ndjson
//
// 浏览器打开 http://<listen>/?token=<上游 token> 即可；Host/Origin 会改写成上游地址，
// 让上游的同源与回环校验照常通过。静态资源（/plugins、/assets、字体图片）只记元数据，不记正文。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Record 是轨迹里的一行。
type Record struct {
	Seq      int64           `json:"seq"`
	Time     string          `json:"time"`
	Kind     string          `json:"kind"` // http | ws-open | ws-frame | ws-close
	Conn     int64           `json:"conn,omitempty"`
	Dir      string          `json:"dir,omitempty"` // up（浏览器→宿主）| down（宿主→浏览器）
	Method   string          `json:"method,omitempty"`
	Path     string          `json:"path,omitempty"`
	Status   int             `json:"status,omitempty"`
	ReqType  string          `json:"reqType,omitempty"`
	ResType  string          `json:"resType,omitempty"`
	ReqBody  json.RawMessage `json:"reqBody,omitempty"`
	ResBody  json.RawMessage `json:"resBody,omitempty"`
	ResBytes int             `json:"resBytes,omitempty"`
	Frame    json.RawMessage `json:"frame,omitempty"`
	Text     string          `json:"text,omitempty"`
}

type recorder struct {
	mu   sync.Mutex
	out  io.Writer
	seq  int64
	conn int64
}

func (r *recorder) write(rec Record) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	rec.Seq = r.seq
	rec.Time = time.Now().UTC().Format(time.RFC3339Nano)
	data, _ := json.Marshal(rec)
	r.out.Write(append(data, '\n'))
}

func (r *recorder) nextConn() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.conn++
	return r.conn
}

// asJSON 返回合法 JSON 原文；否则返回 nil（调用方改记 Text 或长度）。
func asJSON(b []byte) json.RawMessage {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || !json.Valid(b) {
		return nil
	}
	return json.RawMessage(b)
}

func isStatic(path string) bool {
	if strings.HasPrefix(path, "/plugins/") || strings.HasPrefix(path, "/assets/") {
		return true
	}
	for _, ext := range []string{".js", ".css", ".map", ".svg", ".png", ".woff2", ".woff", ".ico", ".webmanifest"} {
		if strings.HasSuffix(path, ext) {
			return true
		}
	}
	return false
}

func main() {
	upstream := flag.String("upstream", "", "上游宿主地址，如 http://127.0.0.1:3111")
	listen := flag.String("listen", "127.0.0.1:3200", "代理监听地址")
	outPath := flag.String("out", "trace.ndjson", "轨迹输出文件")
	flag.Parse()
	if *upstream == "" {
		log.Fatal("dshrecord: -upstream is required")
	}
	target, err := url.Parse(*upstream)
	if err != nil {
		log.Fatal(err)
	}
	f, err := os.Create(*outPath)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	rec := &recorder{out: f}

	proxy := httputil.NewSingleHostReverseProxy(target)
	baseDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		baseDirector(req)
		req.Host = target.Host
		if req.Header.Get("Origin") != "" {
			req.Header.Set("Origin", target.Scheme+"://"+target.Host)
		}
		if ref := req.Header.Get("Referer"); ref != "" {
			if u, err := url.Parse(ref); err == nil {
				u.Scheme, u.Host = target.Scheme, target.Host
				req.Header.Set("Referer", u.String())
			}
		}
		req.Header.Del("Accept-Encoding") // 让响应以明文到达，便于记录
	}
	proxy.ModifyResponse = func(res *http.Response) error {
		req := res.Request
		r := Record{Kind: "http", Method: req.Method, Path: req.URL.RequestURI(), Status: res.StatusCode, ResType: res.Header.Get("Content-Type")}
		if body, ok := req.Context().Value(reqBodyKey{}).([]byte); ok {
			r.ReqType = req.Header.Get("Content-Type")
			if j := asJSON(body); j != nil {
				r.ReqBody = j
			} else if len(body) > 0 {
				r.Text = fmt.Sprintf("<%d bytes request body>", len(body))
			}
		}
		if res.Body != nil {
			body, err := io.ReadAll(res.Body)
			if err != nil {
				return err
			}
			res.Body = io.NopCloser(bytes.NewReader(body))
			res.ContentLength = int64(len(body))
			res.Header.Del("Content-Length")
			r.ResBytes = len(body)
			if !isStatic(req.URL.Path) {
				if j := asJSON(body); j != nil {
					r.ResBody = j
				} else if strings.HasPrefix(r.ResType, "text/html") || strings.HasPrefix(r.ResType, "multipart/") {
					r.Text = string(body)
				}
			}
		}
		rec.write(r)
		return nil
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.EqualFold(req.Header.Get("Upgrade"), "websocket") {
			proxyWebSocket(w, req, target, rec)
			return
		}
		if req.Body != nil && req.Method != http.MethodGet && req.Method != http.MethodHead {
			body, err := io.ReadAll(req.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			req.Body = io.NopCloser(bytes.NewReader(body))
			req = req.WithContext(context.WithValue(req.Context(), reqBodyKey{}, body))
		}
		proxy.ServeHTTP(w, req)
	})

	log.Printf("dshrecord: http://%s → %s, writing %s", *listen, target, *outPath)
	log.Fatal(http.ListenAndServe(*listen, handler))
}

type reqBodyKey struct{}

func proxyWebSocket(w http.ResponseWriter, req *http.Request, target *url.URL, rec *recorder) {
	id := rec.nextConn()
	upURL := *target
	upURL.Scheme = strings.Replace(target.Scheme, "http", "ws", 1)
	upURL.Path = req.URL.Path
	upURL.RawQuery = req.URL.RawQuery

	header := http.Header{}
	for _, k := range []string{"Cookie", "Authorization", "User-Agent"} {
		if v := req.Header.Get(k); v != "" {
			header.Set(k, v)
		}
	}
	header.Set("Origin", target.Scheme+"://"+target.Host)
	var subprotocols []string
	if p := req.Header.Get("Sec-WebSocket-Protocol"); p != "" {
		for _, s := range strings.Split(p, ",") {
			subprotocols = append(subprotocols, strings.TrimSpace(s))
		}
	}

	ctx := context.Background()
	up, res, err := websocket.Dial(ctx, upURL.String(), &websocket.DialOptions{HTTPHeader: header, Subprotocols: subprotocols})
	status := 0
	if res != nil {
		status = res.StatusCode
	}
	rec.write(Record{Kind: "ws-open", Conn: id, Path: req.URL.RequestURI(), Status: status})
	if err != nil {
		rec.write(Record{Kind: "ws-close", Conn: id, Text: "upstream dial: " + err.Error()})
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	down, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true, Subprotocols: subprotocols})
	if err != nil {
		up.Close(websocket.StatusInternalError, "accept failed")
		return
	}
	up.SetReadLimit(-1)
	down.SetReadLimit(-1)

	pump := func(dir string, from, to *websocket.Conn) {
		for {
			typ, data, err := from.Read(ctx)
			if err != nil {
				rec.write(Record{Kind: "ws-close", Conn: id, Dir: dir, Text: err.Error()})
				to.Close(websocket.StatusNormalClosure, "")
				return
			}
			r := Record{Kind: "ws-frame", Conn: id, Dir: dir}
			if j := asJSON(data); typ == websocket.MessageText && j != nil {
				r.Frame = j
			} else {
				r.Text = fmt.Sprintf("<%d bytes %v>", len(data), typ)
			}
			rec.write(r)
			if err := to.Write(ctx, typ, data); err != nil {
				return
			}
		}
	}
	go pump("down", up, down)
	pump("up", down, up)
}
