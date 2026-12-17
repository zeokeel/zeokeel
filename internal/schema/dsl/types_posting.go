package dsl

// Posting 是声明式过账（第 5.x 节，ADR-065）：源对象流转时在同一事务内按 key 定位目标记录并增减数值。
type Posting struct {
	Header
	Spec PostingSpec `json:"spec" jsonschema:"required"`
}

// PostingSpec 是 Posting.spec。
type PostingSpec struct {
	Object    string   `json:"object" jsonschema:"required" jsonschema_description:"源对象"`
	On        []string `json:"on" jsonschema:"required,minItems=1" jsonschema_description:"源对象的流转名：执行这些流转时过账"`
	ReverseOn []string `json:"reverseOn,omitempty" jsonschema_description:"源对象的流转名：执行这些流转时冲销已过账的增量"`
	For       string   `json:"for,omitempty" jsonschema_description:"组成关系名：按每一行明细过账（变量 line）；省略时按源记录本身过账"`
	Where     string   `json:"where,omitempty" jsonschema_description:"CEL：为假的行不过账"`
	Target    string   `json:"target" jsonschema:"required" jsonschema_description:"目标对象（余额类对象）"`
	// Key 是目标字段 → CEL；字段集合必须等于目标对象某个 unique 索引的字段集合。
	Key       map[string]string `json:"key" jsonschema:"required" jsonschema_description:"目标定位：目标字段 → CEL，字段集合须等于目标的某个 unique 索引"`
	Create    bool              `json:"create,omitempty" jsonschema_description:"找不到目标时新建；否则报错"`
	Increment map[string]string `json:"increment,omitempty" jsonschema_description:"目标数值字段 → CEL 增量"`
	Set       map[string]string `json:"set,omitempty" jsonschema_description:"目标字段 → CEL 赋值"`
}

// Conversion 是单据转换（第 5.x 节，ADR-066）：从源单据生成目标单据并回写已转数量。
type Conversion struct {
	Header
	Spec ConversionSpec `json:"spec" jsonschema:"required"`
}

// ConversionSpec 是 Conversion.spec。
type ConversionSpec struct {
	From string `json:"from" jsonschema:"required" jsonschema_description:"源对象"`
	To   string `json:"to" jsonschema:"required" jsonschema_description:"目标对象"`
	When string `json:"when,omitempty" jsonschema_description:"CEL：源单据可转换的条件（self 为源单据）"`
	// Map 是目标表头字段 → CEL（self = 源表头、user、now）。
	Map       map[string]string `json:"map,omitempty" jsonschema_description:"目标表头字段 → CEL（self 为源单据）"`
	Lines     *ConversionLines  `json:"lines,omitempty"`
	ReverseOn []string          `json:"reverseOn,omitempty" jsonschema_description:"目标对象的流转名：执行时冲回已转数量（目标删除总是冲回）"`
	UI        *ActionUI         `json:"ui,omitempty" jsonschema_description:"站点上的按钮设置（ADR-050）"`
}

// ConversionLines 是转换的明细映射。
type ConversionLines struct {
	From     string              `json:"from" jsonschema:"required" jsonschema_description:"源对象的组成关系名"`
	To       string              `json:"to" jsonschema:"required" jsonschema_description:"目标对象的组成关系名"`
	Where    string              `json:"where,omitempty" jsonschema_description:"CEL：为假的源明细不转换（变量 line、self）"`
	Quantity *ConversionQuantity `json:"quantity,omitempty" jsonschema_description:"部分转换：数量字段"`
	// Map 是目标明细字段 → CEL（line = 源明细、self = 源表头）。
	Map map[string]string `json:"map,omitempty" jsonschema_description:"目标明细字段 → CEL（line 为源明细，self 为源单据）"`
}

// ConversionQuantity 是部分转换使用的数量字段。
type ConversionQuantity struct {
	Source    string `json:"source" jsonschema:"required" jsonschema_description:"源明细的数量字段"`
	Converted string `json:"converted" jsonschema:"required" jsonschema_description:"源明细的已转数量字段（回写）"`
	Target    string `json:"target" jsonschema:"required" jsonschema_description:"目标明细的数量字段"`
}
