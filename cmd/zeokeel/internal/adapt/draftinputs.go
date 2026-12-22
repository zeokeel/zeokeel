package adapt

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/physical"
)

// DraftInputSchemas 实现 dsl.Options.OwnCapabilities（ADR-505）：按草稿生成本应用数据能力的 inputSchema，
// 与运行时注册同源（physical → 数据模型 → data.AppCapabilities），保存时据此检查流程调用本应用能力的参数。
// 草稿还不能编译（其他错误已由校验报告）或含外部对象（来源表结构要连库读取）时返回 nil，不检查本应用能力的参数。
// 同一份草稿（保存与随后的发布）只生成一次。
func DraftInputSchemas(app *dsl.App) map[string]json.RawMessage {
	var docs []*dsl.Document
	for _, r := range app.Resources() {
		if d := app.Doc(r); d != nil {
			docs = append(docs, d)
		}
	}
	content := dsl.Content(docs)
	key := sha256.Sum256(append([]byte(app.Key+"\x00"), content...))
	draftInputs.Lock()
	if draftInputs.key == key {
		out := draftInputs.out
		draftInputs.Unlock()
		return out
	}
	draftInputs.Unlock()
	out := draftInputSchemas(app, content)
	draftInputs.Lock()
	draftInputs.key, draftInputs.out = key, out
	draftInputs.Unlock()
	return out
}

var draftInputs struct {
	sync.Mutex
	key [sha256.Size]byte
	out map[string]json.RawMessage
}

func draftInputSchemas(app *dsl.App, content []byte) map[string]json.RawMessage {
	for _, o := range app.Objects {
		if _, ok, _ := dsl.ExternalOf(o, app.Group()); ok {
			return nil
		}
	}
	m, err := physical.Compile(app, physical.Options{Key: app.Key, Content: content, Policies: allowAllPolicies{}})
	if err != nil {
		// 离线校验（zeokeel dsl validate）的文件可能还没有稳定 ID：参数定义与 ID 无关，补上临时 ID 再编译一次。
		var ok bool
		if app, content, ok = withTempIDs(app); !ok {
			return nil
		}
		if m, err = physical.Compile(app, physical.Options{Key: app.Key, Content: content, Policies: allowAllPolicies{}}); err != nil {
			return nil
		}
	}
	dm, err := BuildDataModel(context.Background(), app, m, DataModelOptions{APIGroup: app.Group(),
		Crypto: func(string) (model.FieldCrypto, error) { return noFieldCrypto{}, nil }})
	if err != nil {
		return nil
	}
	specs, err := data.New(data.Deps{}).AppCapabilities(dm)
	if err != nil {
		return nil
	}
	out := make(map[string]json.RawMessage, len(specs))
	for _, sp := range specs {
		if len(sp.Input) > 0 {
			out[sp.ID] = sp.Input
		}
	}
	return out
}

// allowAllPolicies 是只用于生成 inputSchema 的行级策略编译器：参数定义与 RLS 无关，不编译权限。
type allowAllPolicies struct{}

func (allowAllPolicies) RowPolicyUsing(string, json.RawMessage, string) (string, error) {
	return "true", nil
}

// noFieldCrypto 是只用于生成 inputSchema 的加密字段编解码器：参数定义不加解密数据，被调用即报错。
type noFieldCrypto struct{}

var errNoFieldCrypto = errors.New("生成参数定义时不加解密字段")

func (noFieldCrypto) Seal(string, any) (any, any, error) { return nil, nil, errNoFieldCrypto }
func (noFieldCrypto) Open(any) (any, error)              { return nil, errNoFieldCrypto }
func (noFieldCrypto) Predicate(string, string, string, string, any, func(any) string) (string, error) {
	return "", errNoFieldCrypto
}

// withTempIDs 返回补上稳定 ID 后重新解析的应用；已有 ID 不变。
func withTempIDs(app *dsl.App) (*dsl.App, []byte, bool) {
	var b strings.Builder
	for _, r := range app.Resources() {
		if d := app.Doc(r); d != nil {
			b.WriteString("---\n")
			b.WriteString(d.Source)
			if !strings.HasSuffix(d.Source, "\n") {
				b.WriteString("\n")
			}
		}
	}
	src, _, ds := dsl.AssignIDs([]byte(b.String()))
	if ds.HasErrors() {
		return nil, nil, false
	}
	r := dsl.ValidateSource(src, dsl.Options{AppKey: app.Key, Features: dsl.FeaturesAll})
	if r.App == nil {
		return nil, nil, false
	}
	docs, ds := dsl.Parse(src)
	if ds.HasErrors() {
		return nil, nil, false
	}
	return r.App, dsl.Content(docs), true
}

// NoFieldCrypto 是只用于离线编译（生成能力定义、第 8 步运行时检查）的加密字段编解码器：不加解密数据，被调用即报错。
type NoFieldCrypto = noFieldCrypto

// DraftContent 返回补上稳定 ID（已有的不变）的应用与其 content（离线校验的文件可能还没有稳定 ID，ADR-508）。
func DraftContent(app *dsl.App) (*dsl.App, []byte, bool) {
	var docs []*dsl.Document
	missing := false
	for _, r := range app.Resources() {
		if d := app.Doc(r); d != nil {
			docs = append(docs, d)
			if d.ID() == "" {
				missing = true
			}
		}
	}
	if !missing {
		return app, dsl.Content(docs), true
	}
	return withTempIDs(app)
}

// draftInputSchemasUncached 是不经缓存的整应用生成（测试比较用）。
func draftInputSchemasUncached(app *dsl.App) map[string]json.RawMessage {
	var docs []*dsl.Document
	for _, r := range app.Resources() {
		if d := app.Doc(r); d != nil {
			docs = append(docs, d)
		}
	}
	return draftInputSchemas(app, dsl.Content(docs))
}

// DraftObjectInputSchemas 实现 dsl.Options.OwnObjectCapabilities（ADR-512）：只为 objects 中的对象生成数据能力的
// inputSchema（objects 为 nil 时生成应用级能力，即评论）。与 DraftInputSchemas 同源（physical → 数据模型 → data），
// 只是在 dsl.App.Restrict 得到的视图上编译：视图含这些对象及其组成明细、主对象与转换目标，按名字查找仍在完整应用中进行。
// 视图编译不了（如离线校验的文件还没有稳定 ID）时退回整应用生成再取出这些对象的能力。含外部对象时返回 nil（同 DraftInputSchemas）。
func DraftObjectInputSchemas(app *dsl.App, objects []string) map[string]json.RawMessage {
	for _, o := range app.Objects {
		if _, ok, _ := dsl.ExternalOf(o, app.Group()); ok {
			return nil
		}
	}
	svc := data.New(data.Deps{})
	out := map[string]json.RawMessage{}
	if objects == nil {
		stub := &model.App{Key: app.Key}
		for _, o := range app.Objects {
			stub.Objects = append(stub.Objects, &model.Object{Name: o.Metadata.Name})
		}
		addInputs(out, svc.CommentCapabilities(stub))
		return out
	}
	specs, err := DraftObjectSpecs(app, objects)
	if err == nil {
		addInputs(out, specs)
	}
	if err != nil {
		draftObjectFallbacks.Add(1)
		out = map[string]json.RawMessage{}
		all := DraftInputSchemas(app)
		for _, n := range objects {
			prefix := app.Key + "." + n + "."
			for id, s := range all {
				if strings.HasPrefix(id, prefix) && !strings.Contains(id[len(prefix):], ".") {
					out[id] = s
				}
			}
		}
	}
	return out
}

// DraftObjectSpecs 按对象生成数据能力定义（ADR-512）：在 dsl.App.Restrict(app.CapabilityClosure(objects)) 的视图上
// 编译物理模型（不编译行级策略）与数据模型，返回 objects 中各对象的 data.ObjectCapabilities（按 objects 的顺序）。
// 结果与整应用生成（data.AppCapabilities）中这些对象的能力相同（处理函数绑定的是视图的数据模型）。
func DraftObjectSpecs(app *dsl.App, objects []string) ([]contract.CapabilitySpec, error) {
	sub := app.Restrict(app.CapabilityClosure(objects))
	m, err := physical.Compile(sub, physical.Options{Key: app.Key, Policies: allowAllPolicies{}})
	if err != nil {
		return nil, fmt.Errorf("编译物理模型: %w", err)
	}
	dm, err := BuildDataModel(context.Background(), sub, m, DataModelOptions{APIGroup: app.Group(),
		Crypto: func(string) (model.FieldCrypto, error) { return noFieldCrypto{}, nil }})
	if err != nil {
		return nil, fmt.Errorf("生成数据模型: %w", err)
	}
	svc := data.New(data.Deps{})
	var out []contract.CapabilitySpec
	for _, n := range objects {
		mo := dm.Object(n)
		if mo == nil {
			continue
		}
		specs, err := svc.ObjectCapabilities(dm, mo)
		if err != nil {
			return nil, fmt.Errorf("对象 %s 的能力: %w", n, err)
		}
		out = append(out, specs...)
	}
	return out, nil
}

// draftObjectFallbacks 计数退回整应用生成的次数（测试确认比较的确是按对象生成的结果）。
var draftObjectFallbacks atomic.Int64

func addInputs(out map[string]json.RawMessage, specs []contract.CapabilitySpec) {
	for _, sp := range specs {
		if len(sp.Input) > 0 {
			out[sp.ID] = sp.Input
		}
	}
}
