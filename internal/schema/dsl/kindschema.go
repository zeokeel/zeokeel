package dsl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/invopop/jsonschema"
	jsv "github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/jsonfmt"
)

var numberType = reflect.TypeOf(json.Number(""))

// KindSchema 由 Go 类型生成 kind 的 JSON Schema 2020-12（第 5.16 节第 2 步、第 5.2.4 节），
// apiVersion 按组名 group 限定为 <group>/v1alpha1 或 <group>/v1。返回缩进的 JSON。
func KindSchema(k Kind, group string) ([]byte, error) {
	r := newResource(k)
	if r == nil {
		return nil, fmt.Errorf("未知的 kind %q", k)
	}
	ref := &jsonschema.Reflector{
		RequiredFromJSONSchemaTags: true,
		ExpandedStruct:             true,
		Mapper: func(t reflect.Type) *jsonschema.Schema {
			if t == numberType {
				return &jsonschema.Schema{Type: "number"}
			}
			return nil
		},
	}
	s := ref.Reflect(r)
	s.ID = ""
	s.Title = fmt.Sprintf("%s（%s DSL）", k, group)
	vers := make([]any, len(SupportedVersions))
	for i, v := range SupportedVersions {
		vers[i] = APIVersion(group, v)
	}
	if p, ok := s.Properties.Get("apiVersion"); ok {
		p.Enum = vers
	}
	if p, ok := s.Properties.Get("kind"); ok {
		p.Type = ""
		p.Const = string(k)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(s); err != nil {
		return nil, fmt.Errorf("编码 %s 的 JSON Schema: %w", k, err)
	}
	return buf.Bytes(), nil
}

// SchemaFileName 返回 kind 的 JSON Schema 在 dsl/schemas/ 中的文件名。
func SchemaFileName(k Kind) string { return strings.ToLower(string(k)) + ".schema.json" }

// GenerateSchemaFiles 返回全部 kind 的 "文件名 → 内容"。
func GenerateSchemaFiles(group string) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, k := range AllKinds {
		b, err := KindSchema(k, group)
		if err != nil {
			return nil, err
		}
		out[SchemaFileName(k)] = b
	}
	return out, nil
}

// compiledKinds 缓存按组名编译的 kind Schema。
// bounded: 按 DSL 组名一项（服务端固定为部署组名；只有离线 CLI 校验按文档组名，进程短命）。
var compiledKinds sync.Map // group → map[Kind]*jsv.Schema

func kindValidators(group string) (map[Kind]*jsv.Schema, error) {
	if v, ok := compiledKinds.Load(group); ok {
		return v.(map[Kind]*jsv.Schema), nil
	}
	c := jsonfmt.NewCompiler()
	out := map[Kind]*jsv.Schema{}
	for _, k := range AllKinds {
		b, err := KindSchema(k, group)
		if err != nil {
			return nil, err
		}
		doc, err := jsv.UnmarshalJSON(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		url := "urn:zeokeel:dsl:" + strings.ToLower(string(k))
		if err := c.AddResource(url, doc); err != nil {
			return nil, err
		}
		if out[k], err = c.Compile(url); err != nil {
			return nil, fmt.Errorf("编译 %s 的 JSON Schema: %w", k, err)
		}
	}
	compiledKinds.Store(group, out)
	return out, nil
}
