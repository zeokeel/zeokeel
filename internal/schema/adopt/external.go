package adopt

import (
	"fmt"
	"slices"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// External 是外部对象的来源（注解 <api-group>/external 与 external-key，第 10.9.6 节）。
type External = dsl.External

// ExternalOf 读取对象的外部注解（dsl.ExternalOf）。不是外部对象时 ok = false；注解格式错误时返回错误。
func ExternalOf(o *dsl.Object, apiGroup string) (*External, bool, error) {
	ext, ok, err := dsl.ExternalOf(o, apiGroup)
	if err != nil {
		err = fmt.Errorf("对象 %s：%w", o.Metadata.Name, err)
	}
	return ext, ok, err
}

// Takeover 实现第 3 步 "迁入" 的 DSL 改写（第 10.9.6 节）：src 为单个外部 Object 文档，返回去掉
// external / external-key 注解与接入生成的 capabilities.disabled 条目后的普通对象草稿（YAML）。
// 只有 local 连接的表可以直接迁入；表的移动与系统列由迁移引擎的计划完成（本函数不生成 DDL）。
func Takeover(src []byte, apiGroup string) ([]byte, error) {
	docs, ds := dsl.Parse(src)
	if ds.HasErrors() {
		return nil, fmt.Errorf("adopt: 解析 DSL: %s", ds.Error())
	}
	if len(docs) != 1 {
		return nil, fmt.Errorf("adopt: 迁入需要恰好一个 Object 文档，实际 %d 个", len(docs))
	}
	o, isObj := docs[0].Resource.(*dsl.Object)
	if !isObj {
		return nil, fmt.Errorf("adopt: 迁入需要 Object 文档（%v）", docs[0].DecodeErr)
	}
	ext, ok, err := ExternalOf(o, apiGroup)
	if err != nil {
		return nil, fmt.Errorf("adopt: %w", err)
	}
	if !ok {
		return nil, fmt.Errorf("adopt: 对象 %s 不是外部对象", o.Metadata.Name)
	}
	if ext.Connection != ConnLocal {
		return nil, fmt.Errorf("adopt: 对象 %s 来自外部连接 %s，需先经影子同步才能迁入", o.Metadata.Name, ext.Connection)
	}
	delete(o.Metadata.Annotations, apiGroup+"/"+AnnotationExternal)
	delete(o.Metadata.Annotations, apiGroup+"/"+AnnotationExternalKey)
	if len(o.Metadata.Annotations) == 0 {
		o.Metadata.Annotations = nil
	}
	if c := o.Spec.Capabilities; c != nil {
		gen := DisabledVerbs()
		c.Disabled = slices.DeleteFunc(c.Disabled, func(v string) bool { return slices.Contains(gen, v) })
		if len(c.Disabled) == 0 {
			o.Spec.Capabilities = nil
		}
	}
	return marshalYAML(o)
}
