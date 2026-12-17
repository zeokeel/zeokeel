package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/store"
)

// SettingSearchCustomWords 是企业分词词典（第 13.2.1 节、第 15.1.2 节、ADR-057）：字符串数组，每项一个词。
const SettingSearchCustomWords = "search.custom_words"

// MaxCustomWords 是企业分词词典的词数上限；单个词 1–MaxCustomWordRunes 个字符、不含空白字符。
const (
	MaxCustomWords     = 20_000
	MaxCustomWordRunes = 32
)

// SearchReindexJobKind 是应用检索索引重建任务（backfill 队列，unique_key = <kind>:<应用 key>）：
// 导入数据后与企业分词词典变化后入队，由 cmd/zeokeel 处理（第 13.2.1 节）。
const SearchReindexJobKind = "app.search_reindex"

// ParseCustomWords 解析并校验 search.custom_words。
func ParseCustomWords(raw json.RawMessage) ([]string, error) {
	var l []string
	if err := json.Unmarshal(raw, &l); err != nil || l == nil {
		return nil, errors.New("必须是字符串数组，每项一个词")
	}
	if len(l) > MaxCustomWords {
		return nil, fmt.Errorf("最多 %d 个词", MaxCustomWords)
	}
	for _, w := range l {
		n := utf8.RuneCountInString(w)
		if n == 0 || n > MaxCustomWordRunes || strings.IndexFunc(w, unicode.IsSpace) >= 0 {
			return nil, fmt.Errorf("%q 不是合法的词（1–%d 个字符，不含空格）", w, MaxCustomWordRunes)
		}
	}
	return l, nil
}

// CustomWords 读取企业分词词典；未设置或无法解析时返回 nil（供 cmd/zeokeel 加载分词器）。
func (s *Service) CustomWords(ctx context.Context) ([]string, error) {
	var raw json.RawMessage
	err := s.platformRead(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		raw, err = store.GetSetting(ctx, tx, SettingSearchCustomWords)
		if errors.Is(err, store.ErrNotFound) {
			raw, err = nil, nil
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("读取企业分词词典: %w", err)
	}
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	l, err := ParseCustomWords(raw)
	if err != nil {
		return nil, fmt.Errorf("解析企业分词词典: %w", err)
	}
	return l, nil
}

// enqueueSearchReindexAll 在当前事务中为每个 active 应用入队检索重建（企业分词词典变化后，已有索引按旧分词建立）。
// 已有排队或执行中的同一应用重建任务时不重复入队。
func (s *Service) enqueueSearchReindexAll(ctx context.Context, tx pgx.Tx, createdBy uuid.UUID) error {
	rows, err := tx.Query(ctx, `SELECT key FROM platform.app WHERE status = 'active' ORDER BY key`)
	if err != nil {
		return fmt.Errorf("读取应用列表: %w", err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("读取应用列表: %w", err)
	}
	for _, app := range keys {
		payload, _ := json.Marshal(map[string]string{"app": app})
		if _, err := tx.Exec(ctx, enqueueJobSQL, s.d.NewID(), "backfill", SearchReindexJobKind, app, payload, 0, s.d.Now(), 3,
			SearchReindexJobKind+":"+app, createdBy); err != nil {
			return fmt.Errorf("入队检索重建（%s）: %w", app, err)
		}
	}
	if len(keys) > 0 {
		return store.Notify(ctx, tx, store.ChannelJobs, "backfill")
	}
	return nil
}
