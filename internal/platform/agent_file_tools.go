package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 助理文件元工具（第 21.8.7 节，ADR-311～314）：read_file / list_files / search_files / edit_file / write_file，
// 以及交付工具 present_files（ADR-361，agent_workspace_area_service.go）。
// 像 bash、web_fetch 一样是运行时元工具（不是能力、不进 MCP）；员工工作区可用时下发，在平台进程内直接访问工作区。

const (
	AgentToolReadFile    = "read_file"
	AgentToolListFiles   = "list_files"
	AgentToolSearchFiles = "search_files"
	AgentToolEditFile    = "edit_file"
	AgentToolWriteFile   = "write_file"

	agentFileAuditWrite = "platform.assistant.file.write"
	agentFileAuditEdit  = "platform.assistant.file.edit"
)

const (
	agentReadFileSchema = `{"type":"object","properties":{` +
		`"path":{"type":"string","minLength":1,"maxLength":1024,"description":"文件路径：相对工作区（如 uploads/a.yaml）或 /mnt/workspace/… 绝对路径"},` +
		`"offset":{"type":"integer","minimum":1,"description":"从第几行开始（文本按行，表格按数据行；默认 1）。上次结果的 nextOffset 即下一段起点"},` +
		`"limit":{"type":"integer","minimum":1,"maximum":20000,"description":"读取行数，默认 2000"},` +
		`"pages":{"type":"string","maxLength":20,"description":"PDF 页码范围，如 \"1-5\"（单次最多 20 页）"},` +
		`"sheet":{"type":"string","maxLength":200,"description":"Excel 工作表名或序号（默认第一个）"},` +
		`"max_chars":{"type":"integer","minimum":1000,"maximum":200000,"description":"本次最多返回的字符数，默认 64000"}},` +
		`"required":["path"],"additionalProperties":false}`
	agentListFilesSchema = `{"type":"object","properties":{` +
		`"path":{"type":"string","maxLength":1024,"description":"目录，默认工作区根目录"},` +
		`"pattern":{"type":"string","maxLength":200,"description":"文件名通配符，支持 **（如 **/*.xlsx、reports/*.md）"},` +
		`"limit":{"type":"integer","minimum":1,"maximum":1000,"description":"最多返回条数，默认 200"},` +
		`"include_hidden":{"type":"boolean","description":"是否包含隐藏目录（如 .home），默认否"}},"additionalProperties":false}`
	agentSearchFilesSchema = `{"type":"object","properties":{` +
		`"pattern":{"type":"string","minLength":1,"maxLength":1000,"description":"要找的内容（正则表达式，RE2 语法；普通文字直接写）"},` +
		`"path":{"type":"string","maxLength":1024,"description":"在哪个目录或文件里找，默认整个工作区"},` +
		`"glob":{"type":"string","maxLength":200,"description":"只搜这些文件，如 **/*.yaml"},` +
		`"ignore_case":{"type":"boolean","description":"忽略大小写"},` +
		`"context":{"type":"integer","minimum":0,"maximum":5,"description":"每处命中前后各带几行上下文"},` +
		`"mode":{"type":"string","enum":["content","files","count"],"description":"content=命中行（默认）；files=只列文件；count=只计数"},` +
		`"limit":{"type":"integer","minimum":1,"maximum":500,"description":"最多返回条数，默认 100"}},` +
		`"required":["pattern"],"additionalProperties":false}`
	agentEditFileSchema = `{"type":"object","properties":{` +
		`"path":{"type":"string","minLength":1,"maxLength":1024,"description":"文件路径（须本任务中先用 read_file 读过）"},` +
		`"old_text":{"type":"string","minLength":1,"description":"要替换的原文，必须与文件内容完全一致且唯一（含空格、缩进、换行）"},` +
		`"new_text":{"type":"string","description":"替换后的内容"},` +
		`"replace_all":{"type":"boolean","description":"替换所有匹配处，默认否"}},` +
		`"required":["path","old_text","new_text"],"additionalProperties":false}`
	agentWriteFileSchema = `{"type":"object","properties":{` +
		`"path":{"type":"string","minLength":1,"maxLength":1024,"description":"文件路径；覆盖已有文件前须先用 read_file 读过"},` +
		`"content":{"type":"string","description":"完整的文件内容（≤ 2 MB）"}},` +
		`"required":["path","content"],"additionalProperties":false}`
)

func isAgentFileTool(name string) bool {
	switch name {
	case AgentToolReadFile, AgentToolListFiles, AgentToolSearchFiles, AgentToolEditFile, AgentToolWriteFile, AgentToolPresentFiles:
		return true
	}
	return false
}

// agentFileToolDefs 是五个文件工具的定义。
func agentFileToolDefs() []AgentToolDef {
	return []AgentToolDef{
		{Name: AgentToolReadFile, Title: "读取文件",
			Description: "读取员工工作区（/mnt/workspace）中的文件。文本按行返回并带行号（默认一次 2000 行，超长行截断，结果会说明总行数与下一段 offset）；" +
				"自动识别 UTF-8 / GBK 等编码；CSV / Excel 返回表头与行（Excel 可选工作表）；Word / PPT 提取正文与标题层级；JSON 格式化；PDF 按页提取文字（pages）；图片返回尺寸。分析文件请优先用它一次大块读取。",
			InputSchema: json.RawMessage(agentReadFileSchema)},
		{Name: AgentToolListFiles, Title: "列出文件",
			Description: "列出工作区中的文件（按修改时间从新到旧，含大小与类型），可用 pattern 通配符筛选（支持 **）。默认不含 .home 等隐藏目录。",
			InputSchema: json.RawMessage(agentListFilesSchema)},
		{Name: AgentToolSearchFiles, Title: "搜索文件内容",
			Description: "在工作区文件中按正则搜索内容，返回文件、行号与命中行（可带上下文行），或只列文件 / 只计数。跳过二进制与超过 10 MB 的文件。找内容时用它，不要用 bash grep。",
			InputSchema: json.RawMessage(agentSearchFilesSchema)},
		{Name: AgentToolEditFile, Title: "修改文件",
			Description: "精确替换工作区文本文件中的一段内容（不是正则）。old_text 必须唯一匹配（否则报出匹配数，或设 replace_all）；修改前须在本任务中用 read_file 读过该文件。返回改动差异。",
			InputSchema: json.RawMessage(agentEditFileSchema)},
		{Name: AgentToolWriteFile, Title: "写入文件",
			Description: "在工作区新建文件或整体覆盖文件（自动创建上级目录）。覆盖已有文件前须先用 read_file 读过；只改局部请用 edit_file。",
			InputSchema: json.RawMessage(agentWriteFileSchema)},
		agentPresentFilesDef(),
	}
}

const agentFilePrompt = "- 员工的文件在工作区 /mnt/workspace（上传的文件在 uploads/）。分析文件优先用 read_file 一次大块读取（一次可读 2000 行；PDF / Word / Excel / PPT 也直接 read_file），" +
	"不要用 bash 的 cat / head / sed 分段读；找内容用 search_files（不要用 bash grep）；列文件用 list_files。\n" +
	"- 改文件：先 read_file，再用 edit_file 精确替换（old_text 要唯一）；生成新文件用 write_file。这些只写员工自己的工作区，不需要员工确认。\n" +
	"- 工具结果提示 \"完整输出已保存\" 时，按给出的路径（.zeokeel/runs/…）用 read_file 分段读取或 search_files 搜索，不要把它们复制到 outputs/。\n" +
	"- 工作区分区（务必遵守，员工的文件列表才不会被弄乱）：\n" +
	"  · 过程文件（脚本、临时数据、下载的包、试算结果）写在草稿区——bash 的当前目录就是草稿区（环境变量 $WORK），用相对路径即可；" +
	"不要写到工作区根目录或 uploads/。草稿区员工看不到，对话闲置一段时间后自动清理。\n" +
	"  · 交给员工的最终文件放到 outputs/（$OUTPUTS），用员工看得懂的中文文件名；完成后调用 present_files 提交给员工" +
	"（草稿区里的文件会被移动到 outputs/，之后继续修改 outputs/ 里的那份）。\n" +
	"  · 员工让你改他已有的文件时原地修改（平台自动留历史版本）；员工指定了保存位置就按员工说的放。bash 里引用员工文件用绝对路径或 $UPLOADS。\n"

// agentFileToolsAvailable 报告该任务能否使用文件工具（员工工作区可用）。
func (s *Service) agentFileToolsAvailable(task *Task) bool {
	if task == nil || task.UserID == uuid.Nil {
		return false
	}
	_, ok, err := s.assistantWorkspaceDir(task.UserID)
	return err == nil && ok
}

// agentFileTools 返回本回合追加的文件工具与系统提示【文件】段（含员工提到的文件概况）；不可用时返回空。
func (s *Service) agentFileTools(ctx context.Context, task *Task) ([]AgentToolDef, string) {
	if !s.agentFileToolsAvailable(task) {
		return nil, ""
	}
	prompt := "\n【文件】\n" + agentFilePrompt
	if mentioned := s.agentMentionedFilesPrompt(ctx, task); mentioned != "" {
		prompt += "\n【员工提到的文件】\n" + mentioned
	}
	return agentFileToolDefs(), prompt
}

// agentFileToolTitle 是时间线上的业务化标题（结果到达后界面再补行号 / 条数）。
func agentFileToolTitle(call agentToolCall) string {
	var in struct {
		Path    string `json:"path"`
		Pattern string `json:"pattern"`
	}
	_ = json.Unmarshal(call.Input, &in)
	name := ""
	if rel, err := agentWorkspaceRel(in.Path); err == nil && rel != "." {
		name = path.Base(rel)
	}
	switch call.Name {
	case AgentToolReadFile:
		if name != "" {
			return "读取 " + name
		}
		return "读取文件"
	case AgentToolListFiles:
		if p := strings.TrimSpace(in.Pattern); p != "" {
			return "查找文件：" + truncateAgentRunes(p, 60)
		}
		return "列出工作区文件"
	case AgentToolSearchFiles:
		if p := strings.TrimSpace(in.Pattern); p != "" {
			return "在工作区搜索 '" + truncateAgentRunes(p, 40) + "'"
		}
		return "在工作区搜索"
	case AgentToolEditFile:
		if name != "" {
			return "修改 " + name
		}
		return "修改文件"
	case AgentToolWriteFile:
		if name != "" {
			return "写入 " + name
		}
		return "写入文件"
	case AgentToolPresentFiles:
		var p struct {
			Paths []string `json:"paths"`
		}
		_ = json.Unmarshal(call.Input, &p)
		if len(p.Paths) == 1 {
			return "交给你：" + path.Base(strings.TrimSpace(p.Paths[0]))
		}
		if len(p.Paths) > 1 {
			return "交给你 " + strconv.Itoa(len(p.Paths)) + " 个文件"
		}
		return "交给你文件"
	}
	return call.Name
}

// agentFileOutcome 是一次文件工具调用的结果。
type agentFileOutcome struct {
	Raw      json.RawMessage
	IsError  bool
	Extra    map[string]any
	ImageRef string // 交给多模态模型的图片（工作区相对路径；字节不进回合记录）
}

func agentFileErrOutcome(err error, extra map[string]any) agentFileOutcome {
	code, msg := "failed", "文件操作失败，请稍后重试"
	var fe *agentFileError
	var ce *contract.Error
	switch {
	case errors.As(err, &fe):
		code, msg = fe.Code, fe.Msg
	case errors.As(err, &ce) && ce.Message != "":
		code, msg = string(ce.Code), ce.Message
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		code, msg = "canceled", "操作已取消"
	}
	raw, _ := json.Marshal(map[string]any{"error": map[string]any{"code": code, "message": msg}})
	if extra == nil {
		extra = map[string]any{}
	}
	extra["error"] = true
	return agentFileOutcome{Raw: raw, IsError: true, Extra: extra}
}

// agentJSONNoEscape 序列化为 JSON（不转义 <>&，减少模型看到的 <）。
func agentJSONNoEscape(v any) json.RawMessage {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return json.RawMessage(bytes.TrimRight(b.Bytes(), "\n"))
}

func agentFileVersion(st *agentFileStamp) string {
	if st == nil {
		return ""
	}
	return strconv.FormatInt(st.ModNano, 36) + "-" + strconv.FormatInt(st.Size, 36)
}

// runAgentFileTool 执行一次文件工具调用（同步）。
func (s *Service) runAgentFileTool(ctx context.Context, task *Task, call agentToolCall, imagesOK bool) agentFileOutcome {
	extra := map[string]any{}
	if call.InputError != "" {
		return agentFileErrOutcome(agentFileErrf("invalid_input", "参数不合法：%s", call.InputError), extra)
	}
	if task == nil || task.UserID == uuid.Nil {
		return agentFileErrOutcome(agentFileErrf("unavailable", "工作区不可用"), extra)
	}
	write := call.Name == AgentToolEditFile || call.Name == AgentToolWriteFile || call.Name == AgentToolPresentFiles
	dir, ok, err := s.assistantWorkspaceFor(ctx, task.UserID, write)
	if err != nil || !ok {
		return agentFileErrOutcome(agentFileErrf("unavailable", "工作区暂不可用（助理电脑未启用或正在维护），请稍后再试"), extra)
	}
	switch call.Name {
	case AgentToolReadFile:
		var in agentReadFileIn
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return agentFileErrOutcome(agentFileErrf("invalid_input", "参数不合法"), extra)
		}
		out, err := agentReadFile(ctx, dir, in)
		info := map[string]any{"op": "read"}
		if out.rel != "" {
			info["path"], info["name"] = out.rel, path.Base(out.rel)
		}
		extra["file"] = info
		if err != nil {
			return agentFileErrOutcome(err, extra)
		}
		info["kind"] = out.Kind
		for k, v := range map[string]int{"startLine": out.StartLine, "endLine": out.EndLine, "totalLines": out.TotalLines, "totalRows": out.TotalRows, "totalPages": out.TotalPages} {
			if v > 0 {
				info[k] = v
			}
		}
		if out.Pages != "" {
			info["pages"] = out.Pages
		}
		if out.Sheet != "" {
			info["sheet"] = out.Sheet
		}
		body := struct {
			agentReadFileOut
			FileVersion string `json:"fileVersion"`
		}{out, agentFileVersion(out.fstamp)}
		res := agentFileOutcome{Raw: agentJSONNoEscape(body), Extra: extra}
		if out.Kind == "image" {
			if imagesOK && out.imageOK {
				res.ImageRef = out.rel
				body.Note = "图片已附在本结果中，可以直接查看"
			} else if imagesOK {
				body.Note = "图片超过 3.75 MB 或格式不支持直接查看，只能提供尺寸与类型；可用 bash 缩小后再读"
			} else {
				body.Note = "当前模型不能直接看图，只能提供尺寸与类型"
			}
			res.Raw = agentJSONNoEscape(body)
		}
		return res
	case AgentToolListFiles:
		var in agentListFilesIn
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return agentFileErrOutcome(agentFileErrf("invalid_input", "参数不合法"), extra)
		}
		out, err := agentListFiles(ctx, dir, in)
		info := map[string]any{"op": "list"}
		if in.Pattern != "" {
			info["query"] = in.Pattern
		}
		if out.rel != "" && out.rel != "." {
			info["path"] = out.rel
		}
		extra["file"] = info
		if err != nil {
			return agentFileErrOutcome(err, extra)
		}
		info["count"] = out.Total
		return agentFileOutcome{Raw: agentJSONNoEscape(out), Extra: extra}
	case AgentToolSearchFiles:
		var in agentSearchFilesIn
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return agentFileErrOutcome(agentFileErrf("invalid_input", "参数不合法"), extra)
		}
		info := map[string]any{"op": "search", "query": in.Pattern}
		extra["file"] = info
		out, err := agentSearchFiles(ctx, dir, in)
		if err != nil {
			return agentFileErrOutcome(err, extra)
		}
		info["count"] = out.Total
		hits := []map[string]any{}
		seen := map[string]int{}
		for _, m := range out.Matches {
			if _, ok := seen[m.Path]; !ok && len(hits) < 20 {
				seen[m.Path] = len(hits)
				hits = append(hits, map[string]any{"path": m.Path, "count": 0, "line": m.Line})
			}
			if i, ok := seen[m.Path]; ok {
				hits[i]["count"] = hits[i]["count"].(int) + 1
			}
		}
		for _, f := range out.Files {
			if len(hits) < 20 {
				hits = append(hits, map[string]any{"path": f.Path, "count": f.Count})
			}
		}
		if len(hits) > 0 {
			info["files"] = hits
		}
		return agentFileOutcome{Raw: agentJSONNoEscape(out), Extra: extra}
	case AgentToolEditFile, AgentToolWriteFile:
		return s.runAgentFileWrite(ctx, task, call, dir, extra)
	case AgentToolPresentFiles:
		return s.runAgentPresentFiles(ctx, task, call, dir, extra)
	}
	return agentFileErrOutcome(agentFileErrf("unknown_tool", "未知的文件工具"), extra)
}

func (s *Service) runAgentFileWrite(ctx context.Context, task *Task, call agentToolCall, dir string, extra map[string]any) agentFileOutcome {
	var p struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(call.Input, &p)
	rel, rerr := agentWorkspaceRel(p.Path)
	op := "edit"
	if call.Name == AgentToolWriteFile {
		op = "write"
	}
	info := map[string]any{"op": op}
	if rerr == nil && rel != "." {
		info["path"], info["name"] = rel, path.Base(rel)
	}
	extra["file"] = info
	if rerr != nil {
		return agentFileErrOutcome(rerr, extra)
	}
	known, err := s.agentKnownFileStamp(ctx, task.ID, rel)
	if err != nil {
		return agentFileErrOutcome(err, extra)
	}
	// 历史版本（ADR-349）：覆盖已有报告类文件前保存旧内容
	_, _ = s.captureFileVersion(ctx, task.UserID, dir, rel, FileVersionBeforeEdit, &task.ID)
	var out agentFileChange
	capID := agentFileAuditEdit
	if call.Name == AgentToolEditFile {
		var in agentEditFileIn
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return agentFileErrOutcome(agentFileErrf("invalid_input", "参数不合法"), extra)
		}
		out, err = agentEditFile(ctx, dir, in, known)
	} else {
		capID = agentFileAuditWrite
		var in agentWriteFileIn
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return agentFileErrOutcome(agentFileErrf("invalid_input", "参数不合法"), extra)
		}
		out, err = agentWriteFile(ctx, dir, in, known)
	}
	if err != nil {
		return agentFileErrOutcome(err, extra)
	}
	summary := map[string]any{"bytes": out.Bytes, "added": out.Added, "removed": out.Removed}
	if out.Created {
		summary["created"] = true
	}
	s.agentFileAudit(ctx, task, capID, map[string]any{"path": rel}, summary)
	_, _ = s.captureFileVersion(ctx, task.UserID, dir, rel, FileVersionAIWrite, &task.ID)
	info["added"], info["removed"] = out.Added, out.Removed
	if out.Created {
		info["created"] = true
	}
	if out.Diff != "" {
		info["diff"] = out.Diff
	}
	body := struct {
		agentFileChange
		FileVersion string `json:"fileVersion"`
	}{out, agentFileVersion(out.fstamp)}
	return agentFileOutcome{Raw: agentJSONNoEscape(body), Extra: extra}
}

// agentKnownFileStamp 从本任务已记录的 read_file / edit_file / write_file 结果中找该文件最近一次的版本。
func (s *Service) agentKnownFileStamp(ctx context.Context, taskID uuid.UUID, rel string) (*agentFileStamp, error) {
	turns, err := s.ListTurns(ctx, taskID)
	if err != nil {
		return nil, err
	}
	var found *agentFileStamp
	for _, t := range turns {
		for _, c := range t.ToolCalls {
			if c.CapabilityID != AgentToolReadFile && c.CapabilityID != AgentToolEditFile && c.CapabilityID != AgentToolWriteFile {
				continue
			}
			var r struct {
				Path        string `json:"path"`
				FileVersion string `json:"fileVersion"`
			}
			if json.Unmarshal(c.Result, &r) != nil || r.FileVersion == "" {
				continue
			}
			pr, err := agentWorkspaceRel(r.Path)
			if err != nil || pr != rel {
				continue
			}
			a, b, ok := strings.Cut(r.FileVersion, "-")
			mod, e1 := strconv.ParseInt(a, 36, 64)
			size, e2 := strconv.ParseInt(b, 36, 64)
			if ok && e1 == nil && e2 == nil {
				found = &agentFileStamp{Path: rel, ModNano: mod, Size: size}
			}
		}
	}
	return found, nil
}

// agentFileAudit 写文件写入审计（路径与行数，不含正文）。
func (s *Service) agentFileAudit(ctx context.Context, task *Task, capID string, args, summary map[string]any) {
	if task == nil || task.UserID == uuid.Nil {
		return
	}
	args["taskId"] = task.ID
	a, _ := json.Marshal(args)
	sum, _ := json.Marshal(summary)
	uid := task.UserID
	clientID := "agent:" + task.ID.String()
	channel := string(contract.ChannelAgent)
	zero := 0
	err := store.InTx(context.WithoutCancel(ctx), s.d.DB, store.TxOptions{Role: store.RolePlatformRW}, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.AppendAudit(ctx, tx, store.PlatformAuditChain(), store.AuditEntry{
			ID: s.d.NewID(), At: s.d.Now(), UserID: &uid, ClientID: &clientID, Channel: &channel,
			CapabilityID: capID, Outcome: auditOK, Args: a, ResultSummary: sum, DurationMS: &zero,
		})
		return err
	})
	if err != nil && s.d.Logger != nil {
		s.d.Logger.WarnContext(ctx, "写文件工具审计失败", "task", task.ID, "cap", capID, "err", err)
	}
}
