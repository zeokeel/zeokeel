package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data/model"
)

// expandCrossApp 展开跨应用引用（第 5.5.3 节）：通过目标应用的 <app>.<object>.get 能力以当前用户身份取标题字段，
// 把 items 中的目标 ID 替换为 {id, title}（标题为空或不可读时省略 title，同 expand）；无权读取、记录不存在、
// 目标应用不存在或不可用时为 null。同一目标记录只调用一次。能力错误（contract.Error）以外的错误向上返回。
func (s *Service) expandCrossApp(ctx context.Context, p *contract.Principal, fields []*model.Field, items []map[string]any) error {
	for _, f := range fields {
		capID := f.Ref.App + "." + f.Ref.Object + ".get"
		title := ""
		if s.d.CrossApp != nil {
			if a, err := s.snapshot(ctx, f.Ref.App); err == nil {
				if o := a.Object(f.Ref.Object); o != nil {
					title = o.TitleField
				}
			}
		}
		cache := map[string]any{}
		for _, it := range items {
			v, ok := it[f.Name]
			if !ok || v == nil {
				continue
			}
			id, _ := v.(string)
			ref, done := cache[id]
			if !done {
				var err error
				if ref, err = s.crossAppRef(ctx, p, capID, id, title); err != nil {
					return err
				}
				cache[id] = ref
			}
			it[f.Name] = ref
		}
	}
	return nil
}

// crossAppRef 读取一条跨应用目标记录的 {id, title}；不可读时返回 nil。title 为空表示目标不可用。
func (s *Service) crossAppRef(ctx context.Context, p *contract.Principal, capID, id, title string) (any, error) {
	if title == "" {
		return nil, nil
	}
	args, err := json.Marshal(map[string]any{"id": id, "fields": []string{title}})
	if err != nil {
		return nil, err
	}
	res, err := s.d.CrossApp.Invoke(ctx, p, capID, args)
	if err != nil {
		var ce *contract.Error
		if errors.As(err, &ce) {
			return nil, nil
		}
		return nil, fmt.Errorf("跨应用引用 %s: %w", capID, err)
	}
	var rec map[string]any
	if b, err := json.Marshal(res.Value); err != nil || json.Unmarshal(b, &rec) != nil {
		return nil, fmt.Errorf("跨应用引用 %s: 结果格式错误", capID)
	}
	ref := map[string]any{"id": id}
	if t := rec[title]; t != nil {
		ref["title"] = t
	}
	return ref, nil
}
