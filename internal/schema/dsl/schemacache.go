package dsl

import (
	"bytes"
	"crypto/sha256"
	"sync"

	jsv "github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zeokeel/zeokeel/internal/jsonfmt"
)

// schemaCacheMax 是已编译 JSON Schema 缓存的条目上限；超出时整体清空。
const schemaCacheMax = 4096

var schemaCache = struct {
	sync.Mutex
	m map[[sha256.Size]byte]*jsv.Schema
}{m: map[[sha256.Size]byte]*jsv.Schema{}}

// CompileJSONSchema 编译 JSON Schema（Draft 2020-12，jsonfmt 的格式），按内容哈希缓存。
// 快照重建、草稿校验与发布反复编译同样的对象 Schema，缓存避免重复的元模式校验（第 3.8 节构建预算）。
// 已编译的 Schema 只读，可并发使用；编译失败不缓存。
func CompileJSONSchema(raw []byte) (*jsv.Schema, error) {
	key := sha256.Sum256(raw)
	schemaCache.Lock()
	s, ok := schemaCache.m[key]
	schemaCache.Unlock()
	if ok {
		return s, nil
	}
	val, err := jsv.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	c := jsonfmt.NewCompiler()
	const url = "urn:zeokeel:embedded"
	if err := c.AddResource(url, val); err != nil {
		return nil, err
	}
	s, err = c.Compile(url)
	if err != nil {
		return nil, err
	}
	schemaCache.Lock()
	if len(schemaCache.m) >= schemaCacheMax {
		clear(schemaCache.m)
	}
	schemaCache.m[key] = s
	schemaCache.Unlock()
	return s, nil
}

func schemaCacheLen() int {
	schemaCache.Lock()
	defer schemaCache.Unlock()
	return len(schemaCache.m)
}
