package files

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/store"
)

const exampleFileID = "01937a2b-4c5d-7e6f-8a9b-0c1d2e3f4a5b"

var (
	uploadInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "object": {"type": "string", "description": "目标对象名"},
    "field": {"type": "string", "description": "目标字段名（file 或 multifile 类型）；purpose 为 import 时不传"},
    "purpose": {"type": "string", "enum": ["attachment", "import"], "default": "attachment", "description": "attachment：记录附件；import：导入用的 CSV / XLSX（不关联字段，只有本人可读）"},
    "name": {"type": "string", "minLength": 1, "maxLength": 1024, "description": "原始文件名"},
    "size": {"type": "integer", "minimum": 0, "description": "文件字节数"},
    "mime": {"type": "string", "minLength": 1, "description": "文件 MIME 类型；服务端会按内容检测并校验"},
    "sha256": {"type": "string", "pattern": "^[0-9a-fA-F]{64}$", "description": "可选：内容的 SHA-256（十六进制）"},
    "contentBase64": {"type": "string", "description": "可选：≤ 5 MiB 的小文件可直接传 Base64 内容，一步完成上传"},
    "idempotency_key": {"type": "string", "maxLength": 128, "description": "可选：幂等键，重试时使用同一个值（第 10.7 节）"}
  },
  "required": ["object", "name", "size", "mime"],
  "additionalProperties": false
}`)
	uploadOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "fileId": {"type": "string", "format": "uuid"},
    "status": {"type": "string", "enum": ["uploading", "ready"]},
    "uploadUrl": {"type": "string"},
    "uploadToken": {"type": "string"},
    "expiresAt": {"type": "string", "format": "date-time"}
  },
  "required": ["fileId", "status"]
}`)
	fileIDInputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {"fileId": {"type": "string", "format": "uuid", "description": "文件 ID"}},
  "required": ["fileId"],
  "additionalProperties": false
}`)
	getOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "fileId": {"type": "string", "format": "uuid"},
    "name": {"type": "string"},
    "size": {"type": "integer"},
    "mime": {"type": "string"},
    "downloadUrl": {"type": "string"},
    "downloadToken": {"type": "string"},
    "expiresAt": {"type": "string", "format": "date-time"},
    "previewUrl": {"type": "string"}
  },
  "required": ["fileId", "name", "size", "mime", "downloadUrl", "downloadToken", "expiresAt"]
}`)
	textOutputSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "fileId": {"type": "string", "format": "uuid"},
    "status": {"type": "string", "enum": ["none", "pending", "done", "failed", "unsupported"]},
    "text": {"type": "string"}
  },
  "required": ["fileId", "status", "text"]
}`)
)

// Specs 返回应用的附件能力（第 10.4.2 节）：<app>.file.upload（mutation）、file.get、file.extract_text（P1，query），
// 均为 core。能力级授权由 registry 第 ⑤ 步完成；字段可写性、文件可读性在 handler 中判定（第 8.11 节）。
// app 为应用引用：能力 ID、App 与 scope 按应用 key，处理函数按引用访问对应环境（第 6.20.3 节）。
func (s *Service) Specs(app string) []contract.CapabilitySpec {
	key, _ := store.SplitAppRef(app)
	read := []string{"app:" + key + ":read"}
	write := []string{"app:" + key + ":write"}
	base := func(verb, title, desc string) contract.CapabilitySpec {
		return contract.CapabilitySpec{
			ID: key + ".file." + verb, Scope: contract.ScopeApp, App: key, Verb: contract.VerbOther,
			Title: title, Description: desc, Risk: contract.RiskLow, Confirm: contract.ConfirmNone,
			Tier: contract.TierCore, Expose: contract.Exposure{MCP: true, UI: true}, Source: contract.SourceStatic,
		}
	}
	up := base("upload", "上传附件",
		"为对象的附件字段上传文件：先调用本能力声明文件，再用返回的 uploadUrl 以 PUT 上传内容（请求头 Authorization: Upload <uploadToken>，1 小时内有效）；"+
			"≤ 5 MiB 的小文件可直接传 contentBase64 一步完成。得到的 fileId 在记录的 create / update 中填入对应字段即完成关联。")
	up.Kind, up.Input, up.Output = contract.KindMutation, uploadInputSchema, uploadOutputSchema
	up.Scopes, up.RateClass, up.Audit = write, contract.RateWrite, contract.AuditMutation
	up.Idempotent = true // 平台幂等键保证重试不重复声明（第 10.7 节）；MCP 注解 idempotentHint 仍为 false
	up.Examples = []contract.Example{
		{Title: "声明上传一个 PDF", Input: json.RawMessage(`{"object":"contract","field":"scan","name":"合同.pdf","size":204800,"mime":"application/pdf"}`)},
		{Title: "一步上传小文本", Input: json.RawMessage(`{"object":"contract","field":"attachments","name":"备注.txt","size":6,"mime":"text/plain","contentBase64":"5aSH5rOo"}`)},
	}
	up.Handler = func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
		var in UploadInput
		if err := json.Unmarshal(c.Args, &in); err != nil {
			return nil, contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误")
		}
		r, err := s.Upload(ctx, app, c.Principal, in)
		if err != nil {
			return nil, err
		}
		return &contract.Result{Value: r}, nil
	}

	get := base("get", "获取附件下载地址",
		"返回附件的名称、大小、类型与下载地址：GET downloadUrl（请求头 Authorization: Download <downloadToken>），令牌 60 秒内有效。"+
			"只有对引用该文件的记录及其附件字段可读时才能获取；未关联的文件只有上传者可读。")
	get.Kind, get.Input, get.Output = contract.KindQuery, fileIDInputSchema, getOutputSchema
	get.Scopes, get.RateClass, get.Audit = read, contract.RateRead, contract.AuditReadAsync
	get.Examples = []contract.Example{{Title: "获取下载地址", Input: json.RawMessage(`{"fileId":"` + exampleFileID + `"}`)}}
	get.Handler = func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
		id, err := fileIDArg(c.Args)
		if err != nil {
			return nil, err
		}
		r, err := s.Get(ctx, app, c.Principal, id)
		if err != nil {
			return nil, err
		}
		return &contract.Result{Value: r}, nil
	}

	ext := base("extract_text", "读取附件文本",
		"返回附件中提取的文本（PDF、Word、Excel、PowerPoint、TXT、CSV，最多 1 MB）；status 为 pending 表示尚在提取，unsupported 表示该类型不支持。权限与获取下载地址相同。")
	ext.Kind, ext.Input, ext.Output = contract.KindQuery, fileIDInputSchema, textOutputSchema
	ext.Scopes, ext.RateClass, ext.Audit = read, contract.RateRead, contract.AuditReadAsync
	ext.Examples = []contract.Example{{Title: "读取文本", Input: json.RawMessage(`{"fileId":"` + exampleFileID + `"}`)}}
	ext.Handler = func(ctx context.Context, c *contract.Call) (*contract.Result, error) {
		id, err := fileIDArg(c.Args)
		if err != nil {
			return nil, err
		}
		r, err := s.ExtractedText(ctx, app, c.Principal, id)
		if err != nil {
			return nil, err
		}
		return &contract.Result{Value: r}, nil
	}
	return []contract.CapabilitySpec{up, get, ext}
}

func fileIDArg(raw json.RawMessage) (uuid.UUID, error) {
	var a struct {
		FileID string `json:"fileId"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return uuid.Nil, contract.Wrap(contract.CodeInvalidInput, err, "参数格式错误")
	}
	id, err := uuid.Parse(a.FileID)
	if err != nil {
		return uuid.Nil, contract.Errorf(contract.CodeInvalidInput, "fileId 不是合法的 UUID")
	}
	return id, nil
}
