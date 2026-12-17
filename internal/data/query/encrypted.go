package query

import (
	"log/slog"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
	"github.com/zeokeel/zeokeel/internal/data/sensitive"
)

// 加密字段（x-zeokeel-encrypted，第 5.5.10 节）：过滤只允许等值（改写为盲索引比较），
// 不能排序、聚合；读取时解密，解密失败返回 null 并记错误日志（不含密文）。

func noCrypto(f *model.Field) error {
	return contract.Errorf(contract.CodeInternal, "加密字段 %s 未配置数据密钥", f.Name)
}

// encryptedPredicate 把加密字段上的过滤条件改写为盲索引谓词。
func (c *compiler) encryptedPredicate(alias string, f *model.Field, op string, v any) (string, error) {
	if f.Crypto == nil {
		return "", noCrypto(f)
	}
	bcol, err := sensitive.BlindIndexColumn(f.ID)
	if err != nil {
		return "", contract.Wrap(contract.CodeInternal, err, "加密字段的盲索引列名无效")
	}
	return f.Crypto.Predicate(f.ID, col(alias, f.Name), col(alias, bcol), op, v, c.b.param)
}

// rejectEncrypted 拒绝在排序、聚合中使用加密字段。
func rejectEncrypted(f *model.Field, use string) error {
	if f.Encrypted {
		return invalid("加密字段 %s 不能用于%s（只支持等值过滤）", f.Name, use)
	}
	return nil
}

// openField 解密加密字段的列值；失败时返回 nil 并记日志。
func openField(f *model.Field, v any) any {
	if f.Crypto == nil {
		slog.Error("加密字段未配置数据密钥", "field", f.ID)
		return nil
	}
	pt, err := f.Crypto.Open(v)
	if err != nil {
		slog.Error("解密加密字段失败", "field", f.ID, "err", err)
		return nil
	}
	return pt
}
