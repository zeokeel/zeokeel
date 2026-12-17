package store

import (
	"errors"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// MapDBError 把常见的数据库约束错误映射为对外错误；其他错误原样返回（registry 映射为 internal）。
// unique 为「约束名 → 输入字段名」映射；唯一约束命中时返回 validation_failed + FieldErrors（reason FieldValueDuplicate，第 5 章）。
// platform / federation 共用（各包只保留自己的 unique 映射表）。
func MapDBError(err error, unique map[string]string) error {
	if err == nil {
		return nil
	}
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case pgerrcode.UniqueViolation:
			if field, ok := unique[pe.ConstraintName]; ok {
				return FieldDuplicate(field)
			}
			return contract.Wrap(contract.CodeConflict, err, "数据已存在（唯一约束冲突）")
		case pgerrcode.ForeignKeyViolation:
			return contract.Wrap(contract.CodeInvalidInput, err, "引用的数据不存在")
		}
	}
	return err
}

// FieldDuplicate 构造「字段已被使用」的 validation_failed 错误（FieldValueDuplicate，第 5 章规则错误码）。
func FieldDuplicate(field string) *contract.Error {
	msg := field + " 已被使用"
	e := contract.Errorf(contract.CodeValidationFailed, "%s", msg)
	e.FieldErrors = []contract.FieldError{{Field: field, Reason: "FieldValueDuplicate", Message: msg}}
	return e
}
