package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/schema/bundle"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// 本文件是 zeokeel dsl apply（第 15.2 节、ADR-097）：把 Git 目录中的 DSL 经开放 API（API 令牌，ADR-080）推送到某个部署的应用：
// 候选校验 → 按资源保存草稿（目录中没有的已发布资源删除）→ 迁移计划 →（--publish 且风险不超过 --max-risk 时）发布。
// 发布需要人工确认（428）时打印确认地址并以退出码 3 结束，CI 据此暂停等待审批。

// tokenEnv 是 dsl apply 的令牌环境变量。ZEOKEEL_ 前缀的环境变量全部属于服务端配置项（第 15.1.1 节），因此不用该前缀。
const tokenEnv = "ZK_TOKEN"

// exitConfirmationRequired 是发布等待人工确认时的退出码。
const exitConfirmationRequired = 3

// exitCodeError 让命令以指定退出码结束（execute 识别它）。
type exitCodeError struct {
	code int
	err  error
}

func (e *exitCodeError) Error() string { return e.err.Error() }
func (e *exitCodeError) Unwrap() error { return e.err }

// dslApplyOptions 是 dsl apply 的参数。
type dslApplyOptions struct {
	Dir, Server, App, TokenFile string
	PlanOnly, Publish, WriteIDs bool
	MaxRisk                     string // low | medium | high | critical
	Create                      bool
	Name                        string
	pollEvery                   time.Duration // --create 等待应用就绪的轮询间隔（测试缩短）
}

var riskOrder = []string{"low", "medium", "high", "critical"}

// apiError 是开放 API 的错误响应（第 10.5.1 节；428 的确认指引字段在顶层，第 10.6.3 节）。
type apiError struct {
	Status     int    `json:"-"`
	Code       string `json:"code"`
	Message    string `json:"message"`
	ConfirmURL string `json:"confirmUrl"`
}

func (e *apiError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("HTTP %d", e.Status)
	}
	return fmt.Sprintf("%s（%s）", e.Message, e.Code)
}

// apiClient 以 API 令牌调用 POST /api/call/{capability}。
type apiClient struct {
	base  string
	token string
	http  *http.Client
}

func (c *apiClient) call(ctx context.Context, capability string, args any, out any) error {
	body, err := json.Marshal(args)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/call/"+url.PathEscape(capability), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("调用 %s: %w", capability, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("读取 %s 的响应: %w", capability, err)
	}
	if resp.StatusCode != http.StatusOK {
		e := &apiError{Status: resp.StatusCode}
		_ = json.Unmarshal(raw, e)
		return e
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("解析 %s 的响应: %w", capability, err)
	}
	return nil
}

func isAPICode(err error, code string) bool {
	var e *apiError
	return errors.As(err, &e) && e.Code == code
}

// readToken 取 --token-file 的内容（去掉首尾空白），否则取环境变量 ZK_TOKEN。
func readToken(o dslApplyOptions, environ []string) (string, error) {
	if o.TokenFile != "" {
		b, err := os.ReadFile(o.TokenFile)
		if err != nil {
			return "", fmt.Errorf("读取令牌文件: %w", err)
		}
		if t := strings.TrimSpace(string(b)); t != "" {
			return t, nil
		}
		return "", fmt.Errorf("令牌文件 %s 为空", o.TokenFile)
	}
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, tokenEnv+"="); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), nil
		}
	}
	return "", fmt.Errorf("缺少 API 令牌：用 --token-file 指定令牌文件，或设置环境变量 %s", tokenEnv)
}

// baseline 是服务端的基线（草稿，没有草稿时为发布版本）。
type applyBaseline struct {
	ContentHash string `json:"contentHash"`
	Content     struct {
		Resources []json.RawMessage `json:"resources"`
	} `json:"content"`
}

type resourceHead struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name string `json:"name"`
		ID   string `json:"id"`
	} `json:"metadata"`
}

func (c *apiClient) baseline(ctx context.Context, app string) (*applyBaseline, error) {
	var b applyBaseline
	err := c.call(ctx, app+".dsl.draft.get", map[string]any{}, &b)
	if isAPICode(err, "not_found") {
		b = applyBaseline{}
		err = c.call(ctx, app+".dsl.get", map[string]any{}, &b)
		if isAPICode(err, "not_found") {
			return &applyBaseline{}, nil // 尚未发布
		}
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// runDSLApply 执行 zeokeel dsl apply。environ 提供 ZK_TOKEN；client 为 HTTP 客户端。
func runDSLApply(ctx context.Context, w io.Writer, environ []string, client *http.Client, o dslApplyOptions) error {
	if !slices.Contains(riskOrder, o.MaxRisk) {
		return fmt.Errorf("--max-risk 只能是 %s", strings.Join(riskOrder, "、"))
	}
	if o.PlanOnly && o.Publish {
		return fmt.Errorf("--plan-only 与 --publish 不能同时使用")
	}
	token, err := readToken(o, environ)
	if err != nil {
		return err
	}
	in, err := readDSLInput(o.Dir)
	if err != nil {
		return err
	}
	docs, ds := dsl.Parse(in.src)
	if ds.HasErrors() {
		printDiagnostics(w, ds)
		return fmt.Errorf("DSL 语法错误")
	}
	c := &apiClient{base: strings.TrimRight(o.Server, "/"), token: token, http: client}
	if o.Create {
		if err := createFromDir(ctx, w, c, o, docs, in.src); err != nil {
			return err
		}
	}
	base, err := c.baseline(ctx, o.App)
	if err != nil {
		return err
	}
	remove := removedResources(base, docs)
	parts := in.parts()
	edit := map[string]any{"sources": parts}
	if len(remove) > 0 {
		edit["remove"] = remove
	}
	var val struct {
		Valid       bool            `json:"valid"`
		Diagnostics dsl.Diagnostics `json:"diagnostics"`
	}
	if err := c.call(ctx, o.App+".dsl.draft.validate", edit, &val); err != nil {
		return err
	}
	if !val.Valid {
		printDiagnostics(w, val.Diagnostics)
		return fmt.Errorf("DSL 校验失败，未保存")
	}
	save := map[string]any{"resources": parts, "ifContentHash": base.ContentHash}
	if len(remove) > 0 {
		save["remove"] = remove
	}
	var saved struct {
		ContentHash string `json:"contentHash"`
		Valid       bool   `json:"valid"`
	}
	if err := c.call(ctx, o.App+".dsl.draft.save", save, &saved); err != nil {
		return err
	}
	fmt.Fprintf(w, "已保存草稿（内容哈希 %s）\n", saved.ContentHash)
	if o.WriteIDs {
		if err := writeBackIDs(ctx, w, c, o, in); err != nil {
			return err
		}
	}
	var plan struct {
		Risk        string `json:"risk"`
		Summary     string `json:"summary"`
		Text        string `json:"text"`
		Executable  bool   `json:"executable"`
		ContentHash string `json:"contentHash"`
	}
	if err := c.call(ctx, o.App+".dsl.draft.plan", map[string]any{}, &plan); err != nil {
		return err
	}
	fmt.Fprintf(w, "迁移计划：%s\n风险：%s\n%s\n", plan.Summary, plan.Risk, strings.TrimRight(plan.Text, "\n"))
	if !o.Publish {
		return nil
	}
	if !plan.Executable {
		return fmt.Errorf("计划包含不能自动执行的步骤，未发布")
	}
	if slices.Index(riskOrder, plan.Risk) > slices.Index(riskOrder, o.MaxRisk) {
		return fmt.Errorf("计划风险 %s 超过 --max-risk %s，未发布（草稿已保存，可在构建工作室中发布）", plan.Risk, o.MaxRisk)
	}
	var pub struct {
		MigrationID string `json:"migrationId"`
		Status      string `json:"status"`
	}
	err = c.call(ctx, o.App+".dsl.publish", map[string]any{"contentHash": plan.ContentHash}, &pub)
	var ae *apiError
	if errors.As(err, &ae) && (ae.Status == http.StatusPreconditionRequired || ae.Code == "confirmation_required") {
		fmt.Fprintf(w, "发布需要人工确认，请打开：%s\n", ae.ConfirmURL)
		return &exitCodeError{code: exitConfirmationRequired, err: fmt.Errorf("发布等待人工确认")}
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "已发布：迁移 %s（%s）\n", pub.MigrationID, pub.Status)
	return nil
}

// parts 把拼接结果按文件拆开（每个文件一项，单项不超过 draft.save 的 1 MiB 上限）。
func (in *dslInput) parts() []string {
	lines := strings.SplitAfter(string(in.src), "\n")
	out := make([]string, 0, len(in.files))
	for i, f := range in.files {
		end := len(lines)
		if i+1 < len(in.files) {
			end = in.files[i+1].start - 2 // 去掉文件之间的 "---" 行
		}
		out = append(out, strings.Join(lines[f.start-1:end], ""))
	}
	return out
}

// removedResources 返回基线中目录里没有的资源（按稳定 ID，其次 kind 与名称匹配）。
func removedResources(base *applyBaseline, docs []*dsl.Document) []string {
	ids, names := map[string]bool{}, map[string]bool{}
	for _, d := range docs {
		ids[d.ID()] = true
		names[string(d.Kind())+"/"+d.Name()] = true
	}
	var out []string
	for _, raw := range base.Content.Resources {
		var h resourceHead
		if json.Unmarshal(raw, &h) != nil || h.Metadata.ID == "" {
			continue
		}
		if !ids[h.Metadata.ID] && !names[h.Kind+"/"+h.Metadata.Name] {
			out = append(out, h.Metadata.ID)
		}
	}
	return out
}

// createFromDir 以目录内容经 platform.app.import 新建应用（导入保留目录中的稳定 ID），并等待应用就绪。
func createFromDir(ctx context.Context, w io.Writer, c *apiClient, o dslApplyOptions, docs []*dsl.Document, src []byte) error {
	name := o.Name
	if name == "" {
		name = o.App
	}
	group := "zeokeel.io"
	if len(docs) > 0 {
		if g, _, ok := dsl.ParseAPIVersion(docs[0].APIVersion()); ok {
			group = g
		}
	}
	raw, err := bundle.Encode(bundle.New(o.App, name, group, 1, string(src), time.Now()))
	if err != nil {
		return err
	}
	if err := c.call(ctx, "platform.app.import", map[string]any{"key": o.App, "name": name, "content": string(raw)}, nil); err != nil {
		return err
	}
	fmt.Fprintf(w, "已登记应用 %s，等待建库完成…\n", o.App)
	every := o.pollEvery
	if every <= 0 {
		every = 2 * time.Second
	}
	deadline := time.Now().Add(10 * time.Minute)
	for {
		var a struct {
			Status string `json:"status"`
		}
		if err := c.call(ctx, "platform.app.get", map[string]any{"key": o.App}, &a); err != nil && !isAPICode(err, "not_found") {
			return err
		}
		switch a.Status {
		case "active":
			fmt.Fprintf(w, "应用 %s 已就绪\n", o.App)
			return nil
		case "deleted", "deleting", "failed":
			return fmt.Errorf("应用 %s 建库失败（%s）", o.App, a.Status)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待应用 %s 就绪超时", o.App)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

// writeBackIDs 把服务端草稿中的稳定 ID 写回目录中的文件（保留注释与键顺序，只补缺少的 ID）。
func writeBackIDs(ctx context.Context, w io.Writer, c *apiClient, o dslApplyOptions, in *dslInput) error {
	var d applyBaseline
	if err := c.call(ctx, o.App+".dsl.draft.get", map[string]any{}, &d); err != nil {
		return err
	}
	byName := map[string]map[string]any{}
	for _, raw := range d.Content.Resources {
		var h resourceHead
		var m map[string]any
		if json.Unmarshal(raw, &h) == nil && json.Unmarshal(raw, &m) == nil {
			byName[h.Kind+"/"+h.Metadata.Name] = m
		}
	}
	pick := func(kind dsl.Kind, name, path, _ string) string {
		v, _ := jsonPointer(byName[string(kind)+"/"+name], path).(string)
		return v
	}
	single := false
	if fi, err := os.Stat(o.Dir); err == nil && !fi.IsDir() {
		single = true // 单个多文档 YAML 文件
	}
	for _, f := range in.files {
		path := filepath.Join(o.Dir, f.rel)
		if single {
			path = o.Dir
		}
		orig, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("读取 %s: %w", f.rel, err)
		}
		out, assigned, ds := dsl.AssignIDsWith(orig, pick)
		if ds.HasErrors() {
			return fmt.Errorf("%s: 写回稳定 ID: %s", f.rel, ds.Errors().Error())
		}
		if len(assigned) == 0 {
			continue
		}
		if err := writeFileAtomic(path, out); err != nil {
			return err
		}
		fmt.Fprintf(w, "已写回 %d 个稳定 ID：%s\n", len(assigned), f.rel)
	}
	return nil
}

// jsonPointer 在解码后的 JSON 中按 JSON Pointer（RFC 6901）取值；不存在时返回 nil。
func jsonPointer(v any, ptr string) any {
	if ptr == "" {
		return v
	}
	for _, tok := range strings.Split(strings.TrimPrefix(ptr, "/"), "/") {
		tok = strings.ReplaceAll(strings.ReplaceAll(tok, "~1", "/"), "~0", "~")
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[tok]
	}
	return v
}

// printDiagnostics 打印诊断（与 dsl validate 相同的一行一条）。
func printDiagnostics(w io.Writer, ds dsl.Diagnostics) {
	for _, d := range ds {
		where := string(d.Kind)
		if d.Name != "" {
			where += "/" + d.Name
		}
		if d.Path != "" {
			where += " " + d.Path
		}
		fmt.Fprintf(w, "%s %s：%s\n", d.Severity, strings.TrimSpace(where), d.Message)
	}
}
