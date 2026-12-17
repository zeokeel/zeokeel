package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// 审计哈希链（规格第 10.8.1 节，M5）：每条审计记录包含前一条的哈希，平台审计与每个应用的审计各为一条链。

// GenesisHash 是链上第一条记录的 prev_hash（64 个 "0"）。
var GenesisHash = strings.Repeat("0", 64)

// auditHashVersion 是哈希载荷的版本号（载荷中的 "v"）。
const auditHashVersion = 1

// AuditEntry 是一条审计记录（platform.audit 与 app_<key>_sys.audit 的公共列；后三列只在应用审计中出现）。
type AuditEntry struct {
	ID            uuid.UUID
	At            time.Time
	UserID        *uuid.UUID
	ClientID      *string
	Channel       *string
	CapabilityID  string
	Outcome       string
	Args          json.RawMessage // 已脱敏；nil 表示 NULL
	ResultSummary json.RawMessage
	TraceID       *string
	DurationMS    *int
	ObjectID      *string
	RecordIDs     []uuid.UUID
	FieldReads    []string
}

// AuditChain 描述一条审计链：链名、审计表、链头表与可写入的功能角色。
type AuditChain struct {
	Name   string // "platform" 或 "app:<key>"
	Table  string // 已转义的审计表名
	Head   string // 已转义的链头表名
	RWRole string // 对审计表有 INSERT、对链头表有 SELECT/INSERT/UPDATE 的角色
	App    bool   // 应用审计（含 object_id、record_ids、field_reads 列）
}

// PlatformAuditChain 返回平台审计链。
func PlatformAuditChain() AuditChain {
	return AuditChain{Name: "platform", Table: "platform.audit", Head: "platform.audit_chain", RWRole: RolePlatformRW}
}

// AppAuditChain 返回应用 key 的审计链。
func AppAuditChain(key string) (AuditChain, error) {
	n, err := AppNamesFor(key)
	if err != nil {
		return AuditChain{}, err
	}
	sys := ident(n.SysSchema)
	return AuditChain{Name: "app:" + key, Table: sys + ".audit", Head: sys + ".audit_chain", RWRole: n.RWRole, App: true}, nil
}

// DDL 返回为审计表启用哈希链的语句（均可重复执行）：审计表加 chain_seq / prev_hash / hash 列，建链头表并授权。
// 平台链由平台库迁移 0004 执行（以 zeokeel_platform_owner）；应用链由迁移引擎在建系统表时以 zeokeel_app_<key>_owner 执行（第 6.17 节）。
func (c AuditChain) DDL() []string {
	return []string{
		"ALTER TABLE " + c.Table + " ADD COLUMN IF NOT EXISTS chain_seq bigint, ADD COLUMN IF NOT EXISTS prev_hash text, ADD COLUMN IF NOT EXISTS hash text",
		"CREATE INDEX IF NOT EXISTS ix_audit_chain_seq ON " + c.Table + " (chain_seq)",
		"CREATE TABLE IF NOT EXISTS " + c.Head + ` (
  chain      text PRIMARY KEY,
  seq        bigint NOT NULL,
  hash       text NOT NULL,
  updated_at timestamptz NOT NULL
)`,
		"GRANT SELECT, INSERT, UPDATE ON " + c.Head + " TO " + ident(c.RWRole),
	}
}

// CanonicalJSON 返回 JSON 的规范化形式：对象键按 UTF-8 字节序排序，无空白，数字保留原文，
// 字符串按 JSON 最小转义（不转义 < > &）。
func CanonicalJSON(raw []byte) ([]byte, error) {
	v, err := decodeJSON(raw)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := writeCanonical(&b, v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func decodeJSON(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("解析 JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("解析 JSON: 末尾有多余内容")
	}
	return v, nil
}

func writeCanonical(b *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case json.Number:
		b.WriteString(string(x))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case string:
		enc := json.NewEncoder(b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(x); err != nil {
			return err
		}
		b.Truncate(b.Len() - 1) // 去掉 Encode 追加的换行
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeCanonical(b, e); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeCanonical(b, k); err != nil {
				return err
			}
			b.WriteByte(':')
			if err := writeCanonical(b, x[k]); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	default:
		return fmt.Errorf("规范化 JSON: 不支持的类型 %T", v)
	}
	return nil
}

// AuditTime 是写入与哈希使用的时刻：截断到微秒（PG timestamptz 精度）并转为 UTC。
func AuditTime(t time.Time) time.Time { return t.Truncate(time.Microsecond).UTC() }

func strOrNil(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func rawOrNil(r json.RawMessage) (any, error) {
	if len(r) == 0 {
		return nil, nil
	}
	return decodeJSON(r)
}

// AuditHashPayload 返回一条记录的哈希载荷（第 10.8.1 节）：键为 v、chain、seq、prev_hash 与全部审计列，
// 空值与空数组为 null，时刻为 UTC 微秒 RFC 3339，按规范化 JSON 输出。
func AuditHashPayload(chain string, seq int64, prevHash string, e AuditEntry) ([]byte, error) {
	args, err := rawOrNil(e.Args)
	if err != nil {
		return nil, fmt.Errorf("审计 args: %w", err)
	}
	sum, err := rawOrNil(e.ResultSummary)
	if err != nil {
		return nil, fmt.Errorf("审计 result_summary: %w", err)
	}
	m := map[string]any{
		"v": int64(auditHashVersion), "chain": chain, "seq": seq, "prev_hash": prevHash,
		"id": e.ID.String(), "at": AuditTime(e.At).Format("2006-01-02T15:04:05.000000Z"),
		"user_id": nil, "client_id": strOrNil(e.ClientID), "channel": strOrNil(e.Channel),
		"capability_id": e.CapabilityID, "outcome": e.Outcome, "args": args, "result_summary": sum,
		"trace_id": strOrNil(e.TraceID), "duration_ms": nil, "object_id": strOrNil(e.ObjectID),
		"record_ids": nil, "field_reads": nil,
	}
	if e.UserID != nil {
		m["user_id"] = e.UserID.String()
	}
	if e.DurationMS != nil {
		m["duration_ms"] = int64(*e.DurationMS)
	}
	if len(e.RecordIDs) > 0 {
		ids := make([]any, len(e.RecordIDs))
		for i, id := range e.RecordIDs {
			ids[i] = id.String()
		}
		m["record_ids"] = ids
	}
	if len(e.FieldReads) > 0 {
		fs := make([]any, len(e.FieldReads))
		for i, f := range e.FieldReads {
			fs[i] = f
		}
		m["field_reads"] = fs
	}
	var b bytes.Buffer
	if err := writeCanonical(&b, m); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// AuditHash 返回 hex(SHA-256(AuditHashPayload(...)))。
func AuditHash(chain string, seq int64, prevHash string, e AuditEntry) (string, error) {
	p, err := AuditHashPayload(chain, seq, prevHash, e)
	if err != nil {
		return "", err
	}
	s := sha256.Sum256(p)
	return hex.EncodeToString(s[:]), nil
}
