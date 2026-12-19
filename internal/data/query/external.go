package query

import (
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/data/model"
)

// 外部对象的查询编译差异（第 10.9.6 节）：FROM 来源表的派生表——主键列作为 id，row_version、deleted_at 为 NULL
// （共用普通对象的 SQL 形状：deleted_at 条件恒真），业务列按字段逻辑类型转换；没有共享，没有其他系统列。

// expectedType 是字段逻辑类型的列类型（pg_type.typname）；来源列类型相同时不转换（保留索引可用性）。
// bounded: 只读常量表，初始化后不再写入。
var expectedType = map[string]string{"bigint": "int8", "numeric": "numeric", "boolean": "bool", "date": "date",
	"timestamptz": "timestamptz", "time": "time", "uuid": "uuid", "text": "text", "jsonb": "jsonb", "text[]": "_text", "uuid[]": "_uuid"}

// sourceOf 返回对象的 FROM 项（含别名）。
func sourceOf(app *model.App, o *model.Object, alias string) string {
	if o.External != nil {
		return externalSource(app, o, alias)
	}
	return ident(app.Schema(), o.Name) + " " + alias
}

// externalSource 返回外部对象的派生表。
func externalSource(app *model.App, o *model.Object, alias string) string {
	e := o.External
	sel := []string{"src." + ident(e.Key) + ` AS "id"`, `NULL::bigint AS "row_version"`, `NULL::timestamptz AS "deleted_at"`}
	for _, f := range o.Fields {
		if !f.Type.HasColumn() {
			continue
		}
		sel = append(sel, externalColumn(app, f, e.Columns[f.Name])+" AS "+ident(f.Name))
	}
	return "(SELECT " + strings.Join(sel, ", ") + " FROM " + ident(e.Schema, e.Table) + " src) " + alias
}

func externalColumn(app *model.App, f *model.Field, srcType string) string {
	c := "src." + ident(f.Name)
	want := f.Type.CastType()
	switch {
	case srcType == "" || srcType == expectedType[want]:
		return c
	case srcType == "timestamp" && want == "timestamptz":
		tz := app.TimeZone
		if tz == "" {
			tz = "UTC"
		}
		return "(" + c + " AT TIME ZONE '" + strings.ReplaceAll(tz, "'", "''") + "')"
	}
	return c + "::" + want
}

// idCast 返回比较 id 使用的类型。
func idCast(o *model.Object) string {
	if o.External != nil {
		return o.External.KeyCast()
	}
	return "uuid"
}

// checkID 校验 get 的 id：普通对象与 uuid 主键为 uuid；整数主键为对应范围内的十进制整数；文本主键非空。
func checkID(o *model.Object, id string) error {
	switch idCast(o) {
	case "uuid":
		if _, err := uuid.Parse(id); err != nil {
			return invalid("id 必须是 uuid")
		}
	case "smallint", "integer", "bigint":
		bits := map[string]int{"smallint": 16, "integer": 32, "bigint": 64}[idCast(o)]
		if _, err := strconv.ParseInt(id, 10, bits); err != nil {
			return invalid("id 必须是整数")
		}
	default:
		if id == "" {
			return invalid("id 不能为空")
		}
	}
	return nil
}

// idProjection 返回投影中的 id 列：外部对象的 id 一律输出为字符串。
func idProjection(o *model.Object) string {
	if o.External != nil {
		return `to_jsonb(t."id"::text) AS "id"`
	}
	return `to_jsonb(t."id") AS "id"`
}
