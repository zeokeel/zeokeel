package physical

import (
	"fmt"

	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// ExternalTable 是外部对象（第 10.9.6 节）在物理模型中的登记：平台不为它建表、不做漂移检测；
// 迁入（取消外部注解）时，迁移引擎据此从来源表复制数据（Table.AdoptFrom）。
type ExternalTable struct {
	ObjectID   string `json:"objectId"`
	Name       string `json:"name"` // 对象 api_name
	Connection string `json:"connection"`
	Schema     string `json:"schema"`
	Table      string `json:"table"`
	Key        string `json:"key"` // 主键列名
}

// externalOf 返回外部对象的登记；不是外部对象时返回 nil。
func externalOf(app *dsl.App, o *dsl.Object) (*ExternalTable, error) {
	ext, ok, err := dsl.ExternalOf(o, app.Group())
	if !ok {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &ExternalTable{ObjectID: o.Metadata.ID, Name: o.Metadata.Name, Connection: ext.Connection,
		Schema: ext.Schema, Table: ext.Table, Key: ext.Key}, nil
}

// markAdopt 在对象从外部对象变为普通对象（迁入）时，为新表记录来源（只支持 local 连接，第 10.9.6 节）。
func markAdopt(t *Table, prev *Model) error {
	if prev == nil || prev.External == nil {
		return nil
	}
	src := prev.External[t.ObjectID]
	if src == nil {
		return nil
	}
	if src.Connection != "local" {
		return fmt.Errorf("外部对象来自连接 %s，需先经影子同步才能迁入", src.Connection)
	}
	if prev.Tables[t.ObjectID] == nil {
		c := *src
		t.AdoptFrom = &c
	}
	return nil
}

// checkToExternal 拒绝把已有物理表的普通对象改为外部对象：否则迁移计划会 DropTable 丢失数据（第 10.9.6 节）。
func checkToExternal(ext *ExternalTable, prev *Model) error {
	if prev == nil || prev.Tables[ext.ObjectID] == nil {
		return nil
	}
	return fmt.Errorf("对象 %s 已有数据表，不能改为外部对象：请先删除该对象（数据进入回收站，可恢复），再以新的对象 ID 新建外部对象", ext.Name)
}
