package platform

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// 闭包表（第 4.5.2 节：修改 manager_id 或部门父子关系时在同一事务内重算，必须检测并拒绝环）。
const (
	userClosure = "platform.user_closure"
	deptClosure = "platform.department_closure"
)

var errCycle = errors.New("形成环")

// moveInClosure 把节点 id 及其子树挂到 parent 下（parent 为 nil 表示成为根）。
// 以事务级 advisory lock 串行化同一闭包表的结构变更，避免并发移动形成环。table 只能是上面的常量。
func moveInClosure(ctx context.Context, tx pgx.Tx, table string, id uuid.UUID, parent *uuid.UUID) error {
	if table != userClosure && table != deptClosure {
		return fmt.Errorf("未知的闭包表 %s", table)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, table); err != nil {
		return fmt.Errorf("锁定闭包表: %w", err)
	}
	self := `INSERT INTO ` + table + ` (ancestor_id, descendant_id, depth) VALUES ($1, $1, 0) ON CONFLICT DO NOTHING`
	if _, err := tx.Exec(ctx, self, id); err != nil {
		return fmt.Errorf("写入闭包自身行: %w", err)
	}
	if parent != nil {
		if *parent == id {
			return errCycle
		}
		if _, err := tx.Exec(ctx, self, *parent); err != nil {
			return fmt.Errorf("写入闭包自身行: %w", err)
		}
		var cyclic bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE ancestor_id = $1 AND descendant_id = $2)`, id, *parent).
			Scan(&cyclic); err != nil {
			return fmt.Errorf("检测环: %w", err)
		}
		if cyclic {
			return errCycle
		}
	}
	// 删除子树外的祖先到子树的路径
	if _, err := tx.Exec(ctx, `DELETE FROM `+table+`
WHERE descendant_id IN (SELECT descendant_id FROM `+table+` WHERE ancestor_id = $1)
  AND ancestor_id NOT IN (SELECT descendant_id FROM `+table+` WHERE ancestor_id = $1)`, id); err != nil {
		return fmt.Errorf("删除旧路径: %w", err)
	}
	if parent == nil {
		return nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO `+table+` (ancestor_id, descendant_id, depth)
SELECT p.ancestor_id, s.descendant_id, p.depth + s.depth + 1
  FROM `+table+` p, `+table+` s
 WHERE p.descendant_id = $2 AND s.ancestor_id = $1`, id, *parent); err != nil {
		return fmt.Errorf("写入新路径: %w", err)
	}
	return nil
}
