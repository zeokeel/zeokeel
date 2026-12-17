package semantic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Embedder 把文本转换为向量（第 13.3 节：企业配置的嵌入模型接口，平台不内置模型）。
type Embedder interface {
	// Embed 返回与 texts 一一对应的向量，维度均为 Dimensions()。
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	// Model 是写入 search_vec.model 的模型名；更换模型后旧向量视为过期。
	Model() string
	Dimensions() int
}

// HTTPDoer 是出站 HTTP 客户端（*outbound.Client 满足；第 16.6 节：对嵌入接口的请求必须经过 internal/outbound）。
type HTTPDoer interface {
	Do(ctx context.Context, req *http.Request) (*http.Response, error)
}

// 默认值。
const (
	DefaultMaxBatch      = 64
	DefaultMaxInputRunes = 2000
	errBodyRunes         = 200
)

// OpenAIConfig 是 OpenAI 兼容嵌入接口（POST <BaseURL>/embeddings）的配置。
type OpenAIConfig struct {
	BaseURL           string // 例如 https://llm.example.com/v1
	Model             string
	APIKey            string // 非空时以 Authorization: Bearer 发送
	Dimensions        int    // 向量维度（须与向量表一致）
	RequestDimensions bool   // 在请求中携带 dimensions（只有支持可变维度的模型才开启）
	MaxBatch          int    // 每个请求的最多输入条数，默认 64
	MaxInputRunes     int    // 每条输入截断到的字符数，默认 2000
}

// OpenAI 是 OpenAI 兼容嵌入接口的客户端。
type OpenAI struct {
	c   HTTPDoer
	cfg OpenAIConfig
	url string
}

// NewOpenAI 创建嵌入客户端。
func NewOpenAI(c HTTPDoer, cfg OpenAIConfig) (*OpenAI, error) {
	if c == nil {
		return nil, errors.New("嵌入接口: 出站客户端必填")
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("嵌入接口: base_url 无效 %q", cfg.BaseURL)
	}
	if cfg.Model == "" {
		return nil, errors.New("嵌入接口: model 必填")
	}
	if cfg.Dimensions < 1 || cfg.Dimensions > MaxDimensions {
		return nil, fmt.Errorf("嵌入接口: dimensions 须为 1–%d", MaxDimensions)
	}
	if cfg.MaxBatch <= 0 {
		cfg.MaxBatch = DefaultMaxBatch
	}
	if cfg.MaxInputRunes <= 0 {
		cfg.MaxInputRunes = DefaultMaxInputRunes
	}
	return &OpenAI{c: c, cfg: cfg, url: strings.TrimRight(cfg.BaseURL, "/") + "/embeddings"}, nil
}

// Model 返回模型名。
func (o *OpenAI) Model() string { return o.cfg.Model }

// Dimensions 返回向量维度。
func (o *OpenAI) Dimensions() int { return o.cfg.Dimensions }

type embeddingRequest struct {
	Model          string   `json:"model"`
	Input          []string `json:"input"`
	EncodingFormat string   `json:"encoding_format"`
	Dimensions     int      `json:"dimensions,omitempty"`
}

type embeddingResponse struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
}

// Embed 按 MaxBatch 分批请求，返回与 texts 一一对应的向量。
func (o *OpenAI) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, 0, len(texts))
	for i := 0; i < len(texts); i += o.cfg.MaxBatch {
		batch := texts[i:min(len(texts), i+o.cfg.MaxBatch)]
		vs, err := o.embedBatch(ctx, batch)
		if err != nil {
			return nil, err
		}
		out = append(out, vs...)
	}
	return out, nil
}

func truncateRunes(s string, n int) string {
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}

func (o *OpenAI) embedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	req := embeddingRequest{Model: o.cfg.Model, EncodingFormat: "float"}
	for _, t := range texts {
		req.Input = append(req.Input, truncateRunes(t, o.cfg.MaxInputRunes))
	}
	if o.cfg.RequestDimensions {
		req.Dimensions = o.cfg.Dimensions
	}
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("编码嵌入请求: %w", err)
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, o.url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造嵌入请求: %w", err)
	}
	hr.Header.Set("Content-Type", "application/json")
	if o.cfg.APIKey != "" {
		hr.Header.Set("Authorization", "Bearer "+o.cfg.APIKey)
	}
	resp, err := o.c.Do(ctx, hr)
	if err != nil {
		return nil, fmt.Errorf("调用嵌入接口: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取嵌入响应: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("嵌入接口返回 HTTP %d: %s", resp.StatusCode, truncateRunes(strings.TrimSpace(string(raw)), errBodyRunes))
	}
	var er embeddingResponse
	if err := json.Unmarshal(raw, &er); err != nil {
		return nil, fmt.Errorf("解析嵌入响应: %w", err)
	}
	if len(er.Data) != len(texts) {
		return nil, fmt.Errorf("嵌入响应条数 %d 与输入 %d 不符", len(er.Data), len(texts))
	}
	out := make([][]float32, len(texts))
	for _, d := range er.Data {
		if d.Index < 0 || d.Index >= len(texts) || out[d.Index] != nil {
			return nil, fmt.Errorf("嵌入响应的 index %d 无效或重复", d.Index)
		}
		if len(d.Embedding) != o.cfg.Dimensions {
			return nil, fmt.Errorf("嵌入向量维度 %d 与配置的 %d 不符", len(d.Embedding), o.cfg.Dimensions)
		}
		out[d.Index] = d.Embedding
	}
	return out, nil
}
