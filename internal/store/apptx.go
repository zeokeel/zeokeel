package store

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// AppTx 以应用的 rw 角色在应用系统库事务中执行 fn（可选用户会话；sys 为系统 schema 名）。
// files 与 search 的 Service.tx 完全同构，统一到本函数（第 3.3 节：第 3 层包可 import 第 5 层 store）。
// 应用不存在时返回 not_found；事务内不取第二个连接、不做外部 I/O（第 17.6.1 节）。
func AppTx(ctx context.Context, db Beginner, app string, user uuid.UUID, fn func(ctx context.Context, tx pgx.Tx, sys string) error) error {
	names, err := AppNamesFor(app)
	if err != nil {
		return contract.Wrap(contract.CodeNotFound, err, "应用不存在")
	}
	sess := SystemSession("")
	if user != uuid.Nil {
		sess = Session{UserID: user.String()}
	}
	return InTx(ctx, db, TxOptions{Role: names.RWRole, Session: sess}, func(ctx context.Context, tx pgx.Tx) error {
		return fn(ctx, tx, names.SysSchema)
	})
}
