package sqltool

import (
	"database/sql/driver"
	"encoding/base64"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// jsonValue 把 pgx 解码出的列值按列类型转换为 JSON 值（第 10.4.5 节 "值的序列化"）。
func jsonValue(tm *pgtype.Map, oid uint32, v any) any {
	if v == nil {
		return nil
	}
	switch oid {
	case pgtype.JSONOID, pgtype.JSONBOID:
		return v // pgx 已解码为 JSON 值
	}
	switch x := v.(type) {
	case int16:
		return int64(x)
	case int32:
		return int64(x)
	case int64:
		return x
	case uint32:
		return int64(x)
	case float32:
		return float(float64(x))
	case float64:
		return float(x)
	case bool, string:
		return x
	case []byte:
		return base64.StdEncoding.EncodeToString(x)
	case [16]byte:
		return uuid.UUID(x).String()
	case time.Time:
		switch oid {
		case pgtype.DateOID:
			return x.Format("2006-01-02")
		case pgtype.TimestampOID:
			return x.Format("2006-01-02T15:04:05.999999")
		}
		return x.UTC().Format(time.RFC3339Nano)
	case pgtype.Time:
		if !x.Valid {
			return nil
		}
		us := x.Microseconds
		s := fmt.Sprintf("%02d:%02d:%02d", us/3600e6, us/60e6%60, us/1e6%60)
		if f := us % 1e6; f != 0 {
			s += fmt.Sprintf(".%06d", f)
		}
		return s
	case []any:
		elem := elementOID(tm, oid)
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = jsonValue(tm, elem, e)
		}
		return out
	case driver.Valuer: // numeric、interval 等：取 PG 文本表示
		dv, err := x.Value()
		if err != nil || dv == nil {
			return nil
		}
		if s, ok := dv.(string); ok {
			return s
		}
		return fmt.Sprint(dv)
	case fmt.Stringer:
		return x.String()
	}
	return fmt.Sprint(v)
}

func float(f float64) any {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	return f
}

// elementOID 返回数组类型的元素类型 OID；未知时为 0。
func elementOID(tm *pgtype.Map, oid uint32) uint32 {
	t, ok := tm.TypeForOID(oid)
	if !ok {
		return 0
	}
	if ac, ok := t.Codec.(*pgtype.ArrayCodec); ok && ac.ElementType != nil {
		return ac.ElementType.OID
	}
	return 0
}
