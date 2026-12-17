package semantic

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/search"
)

func TestFormatVector(t *testing.T) {
	if got := FormatVector([]float32{1, -2.5, 0.125, 3e-8}); got != "[1,-2.5,0.125,3e-08]" {
		t.Fatalf("got %s", got)
	}
	if got := FormatVector(nil); got != "[]" {
		t.Fatalf("got %s", got)
	}
}

func TestTableDDL(t *testing.T) {
	ext := Extension{Schema: "public", Version: "1.0.0"}
	ddl, err := TableDDL("crm", ext, 768)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(ddl, ";\n")
	for _, s := range []string{
		`CREATE TABLE IF NOT EXISTS "app_crm_sys".search_vec (`,
		`embedding    "public".vector(768) NOT NULL`,
		`PRIMARY KEY (object_id, record_id, source)`,
		`CREATE INDEX IF NOT EXISTS ix_search_vec_embedding ON "app_crm_sys".search_vec USING hnsw (embedding "public".vector_cosine_ops)`,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON "app_crm_sys".search_vec TO "zeokeel_app_crm_rw"`,
	} {
		if !strings.Contains(all, s) {
			t.Errorf("缺少 %s\n%s", s, all)
		}
	}
	for _, bad := range []int{0, -1, MaxDimensions + 1} {
		if _, err := TableDDL("crm", ext, bad); err == nil {
			t.Errorf("维度 %d 应报错", bad)
		}
	}
	if _, err := TableDDL("Bad", ext, 3); err == nil {
		t.Error("非法 key 应报错")
	}
	if _, err := TableDDL("crm", Extension{Schema: ""}, 3); err == nil {
		t.Error("扩展 schema 为空应报错")
	}
}

func TestFuseRRF(t *testing.T) {
	a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	text := []search.Candidate{{ObjectID: "o", RecordID: a, Score: 0.9}, {ObjectID: "o", RecordID: b, Score: 0.5}}
	vec := []search.Candidate{{ObjectID: "o", RecordID: b}, {ObjectID: "o", RecordID: c}, {ObjectID: "p", RecordID: a}, {ObjectID: "o", RecordID: d}}
	got := FuseRRF(60, text, vec)
	// b：1/62 + 1/61；a：1/61；c：1/62；p/a：1/63；d：1/64
	want := []struct {
		obj string
		id  uuid.UUID
		s   float64
	}{{"o", b, 1.0/62 + 1.0/61}, {"o", a, 1.0 / 61}, {"o", c, 1.0 / 62}, {"p", a, 1.0 / 63}, {"o", d, 1.0 / 64}}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i, w := range want {
		if got[i].ObjectID != w.obj || got[i].RecordID != w.id || math.Abs(got[i].Score-w.s) > 1e-12 {
			t.Errorf("%d: %+v want %+v", i, got[i], w)
		}
	}
	if len(FuseRRF(60)) != 0 {
		t.Error("空输入")
	}
}

// fakeEmbeddings 是 OpenAI 兼容的 /v1/embeddings 测试服务。
type fakeEmbeddings struct {
	mu       sync.Mutex
	dims     int
	requests []embeddingRequest
	auth     []string
	status   int
	reverse  bool // 以倒序返回 data（客户端须按 index 排序）
	badDims  bool
	vec      func(text string) []float32
}

func (f *fakeEmbeddings) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path != "/v1/embeddings" || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
		http.Error(w, "bad path", http.StatusNotFound)
		return
	}
	var req embeddingRequest
	body, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	f.requests = append(f.requests, req)
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	if f.status != 0 {
		http.Error(w, `{"error":{"message":"quota exceeded"}}`, f.status)
		return
	}
	type item struct {
		Object    string    `json:"object"`
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	}
	var data []item
	for i, in := range req.Input {
		v := f.vector(in)
		if f.badDims {
			v = v[:len(v)-1]
		}
		data = append(data, item{"embedding", i, v})
	}
	if f.reverse {
		for i, j := 0, len(data)-1; i < j; i, j = i+1, j-1 {
			data[i], data[j] = data[j], data[i]
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data, "model": req.Model})
}

func (f *fakeEmbeddings) vector(text string) []float32 {
	if f.vec != nil {
		return f.vec(text)
	}
	v := make([]float32, f.dims)
	for i := range v {
		v[i] = float32(len([]rune(text))%7 + i)
	}
	return v
}

func testClient(t *testing.T) *outbound.Client {
	t.Helper()
	c, err := outbound.New(outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func newTestEmbedder(t *testing.T, f *fakeEmbeddings, mod func(*OpenAIConfig)) *OpenAI {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cfg := OpenAIConfig{BaseURL: srv.URL + "/v1", Model: "bge-m3", APIKey: "sk-test", Dimensions: f.dims}
	if mod != nil {
		mod(&cfg)
	}
	e, err := NewOpenAI(testClient(t), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestOpenAIEmbedder(t *testing.T) {
	ctx := context.Background()
	f := &fakeEmbeddings{dims: 4, reverse: true}
	e := newTestEmbedder(t, f, func(c *OpenAIConfig) { c.MaxBatch = 2; c.MaxInputRunes = 5 })
	if e.Model() != "bge-m3" || e.Dimensions() != 4 {
		t.Fatal(e.Model(), e.Dimensions())
	}
	vs, err := e.Embed(ctx, []string{"一", "二二", "三三三", "1234567890"})
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 4 || vs[0][0] != 1 || vs[1][0] != 2 || vs[2][0] != 3 || vs[3][0] != 5 {
		t.Fatalf("按 index 对应输入: %v", vs)
	}
	if len(f.requests) != 2 || len(f.requests[0].Input) != 2 || len(f.requests[1].Input) != 2 {
		t.Fatalf("分批: %+v", f.requests)
	}
	if f.requests[1].Input[1] != "12345" || f.requests[0].Model != "bge-m3" || f.requests[0].EncodingFormat != "float" || f.requests[0].Dimensions != 0 {
		t.Fatalf("请求: %+v", f.requests[1])
	}
	if f.auth[0] != "Bearer sk-test" {
		t.Fatalf("Authorization: %q", f.auth[0])
	}
	if vs, err := e.Embed(ctx, nil); err != nil || len(vs) != 0 {
		t.Fatal("空输入不发请求", vs, err)
	}

	// 可选：请求中携带 dimensions；无 API key 时不带 Authorization。
	f2 := &fakeEmbeddings{dims: 3}
	e2 := newTestEmbedder(t, f2, func(c *OpenAIConfig) { c.RequestDimensions = true; c.APIKey = "" })
	if _, err := e2.Embed(ctx, []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if f2.requests[0].Dimensions != 3 || f2.auth[0] != "" {
		t.Fatalf("%+v %q", f2.requests[0], f2.auth[0])
	}
}

func TestOpenAIEmbedderErrors(t *testing.T) {
	ctx := context.Background()
	f := &fakeEmbeddings{dims: 4, status: http.StatusTooManyRequests}
	e := newTestEmbedder(t, f, nil)
	_, err := e.Embed(ctx, []string{"x"})
	if err == nil || !strings.Contains(err.Error(), "429") || strings.Contains(err.Error(), "sk-test") {
		t.Fatalf("HTTP 错误: %v", err)
	}
	f = &fakeEmbeddings{dims: 4, badDims: true}
	e = newTestEmbedder(t, f, nil)
	if _, err := e.Embed(ctx, []string{"x"}); err == nil || !strings.Contains(err.Error(), "维度") {
		t.Fatalf("维度不符: %v", err)
	}
	// 内网 / 回环地址的嵌入服务不需要出站白名单（第 16.6 节、ADR-027）。
	srv := httptest.NewServer(&fakeEmbeddings{dims: 2})
	defer srv.Close()
	plain, _ := outbound.New(outbound.Options{})
	e3, err := NewOpenAI(plain, OpenAIConfig{BaseURL: srv.URL + "/v1", Model: "m", Dimensions: 2})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e3.Embed(ctx, []string{"x"}); err != nil {
		t.Fatalf("回环地址应可访问：%v", err)
	}
	for i, bad := range []OpenAIConfig{
		{BaseURL: "", Model: "m", Dimensions: 2},
		{BaseURL: "ftp://x", Model: "m", Dimensions: 2},
		{BaseURL: "https://x", Model: "", Dimensions: 2},
		{BaseURL: "https://x", Model: "m", Dimensions: 0},
		{BaseURL: "https://x", Model: "m", Dimensions: MaxDimensions + 1},
	} {
		if _, err := NewOpenAI(plain, bad); err == nil {
			t.Errorf("%d: 配置应报错 %+v", i, bad)
		}
	}
	if _, err := NewOpenAI(nil, OpenAIConfig{BaseURL: "https://x", Model: "m", Dimensions: 2}); err == nil {
		t.Error("client 必填")
	}
	_ = fmt.Sprint()
}
