package schema

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// DraftEdit 是候选（第 5.17 节 v2）：基线（当前草稿，无草稿时为当前发布版本）叠加 Sources 中的资源、去掉 Remove 列出的资源。
// dsl.draft.validate / plan 的可选输入；只在内存中组装，不保存。
type DraftEdit struct {
	// Sources 是资源文本（YAML 或 JSON，每项一个或多个文档）：与基线中稳定 ID 相同（无 ID 时 kind 与 name 相同）的资源被替换，
	// 其余追加。缺少的稳定 ID 沿用基线中同一资源、字段、流转、索引的 ID，仍缺少的新分配。
	Sources []string `json:"sources,omitempty"`
	// Remove 是要删除的资源：稳定 ID 或 "<Kind>/<name>"。
	Remove []string `json:"remove,omitempty"`
	// Patches 按路径修改基线中的资源（ADR-511）。
	Patches []ResourcePatch `json:"patches,omitempty"`
	// Renames 是重构操作，在叠加 Sources / Remove / Patches 之后依次执行（ADR-511）。
	Renames []RenameOp `json:"renames,omitempty"`
}

// ResourcePatch 是对基线中一个资源的按路径修改（ADR-511）：只改动 ops 涉及的节点，保留其余文本与注释。
type ResourcePatch struct {
	Resource string `json:"resource"` // 稳定 ID 或 "<Kind>/<name>"
	// IfHash 非空时必须等于该资源当前文本的哈希（TextHash，即 dsl.read 返回的 hash），否则返回 conflict。
	IfHash string        `json:"ifHash,omitempty"`
	Ops    []dsl.PatchOp `json:"ops"`
}

func (e DraftEdit) empty() bool {
	return len(e.Sources) == 0 && len(e.Remove) == 0 && len(e.Patches) == 0 && len(e.Renames) == 0
}

// SaveInput 是 dsl.draft.save 的输入：Source（整份）与 Resources / Remove（按资源）二选一。
type SaveInput struct {
	Source    string   `json:"source,omitempty"`
	Resources []string `json:"resources,omitempty"`
	Remove    []string `json:"remove,omitempty"`
	// Patches 按路径修改资源（ADR-511），可与 Resources / Remove 同时使用。
	Patches []ResourcePatch `json:"patches,omitempty"`
	// Renames 是重构操作（ADR-511），在其余修改之后执行。
	Renames []RenameOp `json:"renames,omitempty"`
	// IfContentHash 非空时必须等于当前草稿（无草稿时为当前发布版本）的 content_hash，否则返回 conflict 且不保存。
	IfContentHash string `json:"ifContentHash,omitempty"`
}

// Candidate 是候选校验（dsl.draft.validate 带 sources / remove）的附加输出：相对基线的资源级变更。
type Candidate struct {
	BaseContentHash string            `json:"baseContentHash"` // 基线（草稿或发布版本）的 content_hash
	ContentHash     string            `json:"contentHash"`     // 候选的 content_hash（接受全部变更后的草稿哈希）
	Changes         []CandidateChange `json:"changes"`
}

// CandidateChange 是候选中的一个资源级变更。After 为规范化后的资源文本（组名已改写、稳定 ID 已补齐）：
// 以它按资源保存草稿后，草稿 sources 中该资源的文本与之相同，AfterHash = sha256(After) 的十六进制。
type CandidateChange struct {
	Change    string  `json:"change"` // added | modified | removed
	Kind      string  `json:"kind"`
	Name      string  `json:"name"`
	ID        string  `json:"id"`
	Title     string  `json:"title,omitempty"` // metadata.title（删除项取基线）
	Before    *string `json:"before,omitempty"`
	After     *string `json:"after,omitempty"`
	AfterHash string  `json:"afterHash,omitempty"`
	// Requires 是本项依赖的其他变更项（"<Kind>/<name>"）：新增 / 修改项引用的其他新增资源与修改的对象；
	// 删除项则为基线中引用它的其他变更项。引用分析见 dsl.References。
	Requires []string `json:"requires"`
}

// TextHash 返回资源文本的哈希（sha256 十六进制），即 CandidateChange.AfterHash 的算法。
func TextHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// prepared 是经过第 5.16 节预处理（组名改写、分配稳定 ID、解析）的 DSL。
type prepared struct {
	docs     []*dsl.Document
	ds       dsl.Diagnostics
	sources  map[string]string
	content  []byte
	hash     string
	assigned []dsl.AssignedID
}

func (s *Service) prepare(src []byte) (*prepared, error) {
	src, ds := dsl.RewriteAPIGroup(src, s.d.APIGroup)
	if ds.HasErrors() {
		return nil, diagError("DSL 语法错误", ds)
	}
	src, assigned, ds := dsl.AssignIDs(src)
	if ds.HasErrors() {
		return nil, diagError("DSL 语法错误", ds)
	}
	docs, ds := dsl.Parse(src)
	if ds.HasErrors() {
		return nil, diagError("DSL 语法错误", ds)
	}
	sources, err := dsl.Sources(docs)
	if err != nil {
		return nil, contract.Errorf(contract.CodeValidationFailed, "%s", err.Error())
	}
	content := dsl.Content(docs)
	return &prepared{docs: docs, ds: ds, sources: sources, content: content, hash: TextHash(string(content)), assigned: assigned}, nil
}

// lockDraft 在事务内串行化同一应用的草稿写入（ifContentHash 的比较与保存之间不被其他保存插入）。
func lockDraft(ctx context.Context, tx pgx.Tx, key string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "zeokeel:dsl_draft:"+key)
	return err
}

// published 返回当前发布版本；尚未发布时返回 nil。
func published(ctx context.Context, tx pgx.Tx, n store.AppNames) (*sysdb.Version, error) {
	st, err := sysdb.GetState(ctx, tx, n)
	if err != nil || st.PublishedVersionNo == nil {
		return nil, err
	}
	return sysdb.GetVersion(ctx, tx, n, *st.PublishedVersionNo)
}

// baseline 返回候选与按资源保存的基线：当前草稿，无草稿时为当前发布版本（都没有时为 nil）。
func baseline(ctx context.Context, tx pgx.Tx, n store.AppNames) (*sysdb.Version, error) {
	d, err := sysdb.GetDraft(ctx, tx, n)
	if err == nil {
		return d, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return published(ctx, tx, n)
}

func hashOf(v *sysdb.Version) string {
	if v == nil {
		return ""
	}
	return v.ContentHash
}

func sourceOf(v *sysdb.Version) string {
	if v == nil {
		return ""
	}
	return JoinSources(v.Content, v.Sources)
}

func checkHash(want string, base *sysdb.Version) error {
	if want == "" || want == hashOf(base) {
		return nil
	}
	e := contract.Errorf(contract.CodeConflict, "草稿已被修改（当前内容哈希 %s），请基于最新草稿重试", hashOf(base))
	e.Details = map[string]any{"contentHash": hashOf(base)}
	return e
}

// resItem 是组装中的一个资源文本。
type resItem struct {
	kind, name, id string
	text           string
	doc            *dsl.Document
}

func (r *resItem) key() string { return r.kind + "/" + r.name }

func itemsOf(src string) []*resItem {
	docs, _ := dsl.Parse([]byte(src))
	out := make([]*resItem, 0, len(docs))
	for _, d := range docs {
		out = append(out, &resItem{kind: string(d.Kind()), name: d.Name(), id: d.ID(), text: withNewline(d.Source), doc: d})
	}
	return out
}

func withNewline(s string) string {
	if !strings.HasSuffix(s, "\n") {
		return s + "\n"
	}
	return s
}

// find 按稳定 ID 或 "<Kind>/<name>" 查找资源。
func find(items []*resItem, ref string) int {
	for i, it := range items {
		if (it.id != "" && it.id == ref) || it.key() == ref {
			return i
		}
	}
	return -1
}

func joinItems(items []*resItem) string {
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = it.text
	}
	return strings.Join(parts, "---\n")
}

// applyEdit 在基线文本上叠加资源文本、去掉删除的资源，返回候选的多文档 YAML。
func (s *Service) applyEdit(baseSrc string, resources, remove []string, patches []ResourcePatch) (string, error) {
	items := itemsOf(baseSrc)
	touched := map[string]bool{}
	for _, ref := range remove {
		i := find(items, ref)
		if i < 0 {
			return "", contract.Errorf(contract.CodeInvalidInput, "要删除的资源 %s 不在草稿中", ref)
		}
		if touched[items[i].key()] {
			return "", contract.Errorf(contract.CodeInvalidInput, "资源 %s 在本次修改中出现多次", items[i].key())
		}
		touched[items[i].key()] = true
		items = append(items[:i], items[i+1:]...)
	}
	for _, text := range resources {
		src, ds := dsl.RewriteAPIGroup([]byte(text), s.d.APIGroup)
		if ds.HasErrors() {
			return "", diagError("DSL 语法错误", ds)
		}
		docs, ds := dsl.Parse(src)
		if ds.HasErrors() {
			return "", diagError("DSL 语法错误", ds)
		}
		if len(docs) == 0 {
			return "", contract.Errorf(contract.CodeInvalidInput, "资源文本为空")
		}
		for _, d := range docs {
			it := &resItem{kind: string(d.Kind()), name: d.Name(), id: d.ID(), text: withNewline(d.Source), doc: d}
			if it.kind == "" || it.name == "" {
				return "", contract.Errorf(contract.CodeInvalidInput, "资源必须有 kind 与 metadata.name")
			}
			if touched[it.key()] {
				return "", contract.Errorf(contract.CodeInvalidInput, "资源 %s 在本次修改中出现多次", it.key())
			}
			touched[it.key()] = true
			i := -1
			if it.id != "" {
				i = find(items, it.id)
			}
			if i < 0 {
				i = find(items, it.key())
			}
			if i < 0 {
				items = append(items, it)
				continue
			}
			out, ds := dsl.InheritIDs(it.text, items[i].doc)
			if ds.HasErrors() {
				return "", diagError("DSL 语法错误", ds)
			}
			it.text = withNewline(out)
			items[i] = it
		}
	}
	// 按路径修改在叠加与删除之后执行：可以改本次新增或替换的资源；同一资源的多项依次执行（ADR-511）。
	for _, p := range patches {
		i := find(items, p.Resource)
		if i < 0 {
			return "", contract.Errorf(contract.CodeInvalidInput, "要修改的资源 %s 不在草稿中（或已在本次修改中删除）", p.Resource)
		}
		it := items[i]
		if h := TextHash(it.text); p.IfHash != "" && p.IfHash != h {
			e := contract.Errorf(contract.CodeConflict, "资源 %s 已被修改（当前哈希 %s），请重新读取后再改", it.key(), h)
			e.Details = map[string]any{"resource": it.key(), "hash": h}
			return "", e
		}
		if len(p.Ops) == 0 {
			return "", contract.Errorf(contract.CodeInvalidInput, "资源 %s 的 ops 不能为空", it.key())
		}
		out, err := dsl.PatchResource(it.text, p.Ops)
		if err != nil {
			return "", contract.Errorf(contract.CodeInvalidInput, "修改资源 %s：%s", it.key(), err.Error())
		}
		docs, ds := dsl.Parse([]byte(out))
		if ds.HasErrors() || len(docs) != 1 {
			return "", contract.Errorf(contract.CodeInvalidInput, "修改资源 %s 后无法解析", it.key())
		}
		items[i] = &resItem{kind: it.kind, name: it.name, id: it.id, text: withNewline(docs[0].Source), doc: docs[0]}
	}
	return joinItems(items), nil
}

// candidate 在事务中组装候选：返回基线与预处理后的候选。
func (s *Service) candidate(ctx context.Context, tx pgx.Tx, n store.AppNames, e DraftEdit) (*sysdb.Version, *prepared, error) {
	base, err := baseline(ctx, tx, n)
	if err != nil {
		return nil, nil, err
	}
	src, err := s.applyEdit(sourceOf(base), e.Sources, e.Remove, e.Patches)
	if err != nil {
		return nil, nil, err
	}
	if src, err = s.applyRenames(ctx, tx, n, n.Key, src, e.Renames); err != nil {
		return nil, nil, err
	}
	pr, err := s.prepare([]byte(src))
	if err != nil {
		return nil, nil, err
	}
	return base, pr, nil
}

// ValidateCandidate 校验候选（第 5.16 节第 1–6 步），返回诊断与相对基线的资源级变更；不保存。
func (s *Service) ValidateCandidate(ctx context.Context, key string, e DraftEdit) (*ValidateResult, error) {
	var out *ValidateResult
	err := s.rw(ctx, key, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		base, pr, err := s.candidate(ctx, tx, n, e)
		if err != nil {
			return err
		}
		r, err := s.validateDocs(ctx, tx, n, key, pr.docs, pr.ds)
		if err != nil {
			return err
		}
		out = &ValidateResult{Valid: r.OK(), Diagnostics: r.Diagnostics, Candidate: candidateOf(base, pr)}
		if out.Diagnostics == nil {
			out.Diagnostics = dsl.Diagnostics{}
		}
		return nil
	})
	return out, err
}

// PlanCandidate 对候选生成差异与迁移计划（不保存）；ContentHash 为候选的哈希。不能与预演同时使用。
func (s *Service) PlanCandidate(ctx context.Context, key string, e DraftEdit, po PlanOptions) (*PlanResult, error) {
	if po.Rehearse {
		return nil, contract.Errorf(contract.CodeInvalidInput, "sources / remove 不能与 rehearse 同时使用")
	}
	var out *PlanResult
	err := s.rw(ctx, key, uuid.Nil, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		_, pr, err := s.candidate(ctx, tx, n, e)
		if err != nil {
			return err
		}
		d := &sysdb.Version{Content: pr.content, Sources: pr.sources, ContentHash: pr.hash}
		out, _, err = s.planDraft(ctx, tx, n, key, d, PublishOptions{}, "")
		return err
	})
	return out, err
}

// candidateOf 计算候选相对基线的资源级变更与依赖（按 kind、name 排序）。
func candidateOf(base *sysdb.Version, pr *prepared) *Candidate {
	baseItems := itemsOf(sourceOf(base))
	baseByID := map[string]*resItem{}
	var baseDocs []*dsl.Document
	for _, it := range baseItems {
		baseByID[it.id] = it
		baseDocs = append(baseDocs, it.doc)
	}
	c := &Candidate{BaseContentHash: hashOf(base), ContentHash: pr.hash, Changes: []CandidateChange{}}
	seen := map[string]bool{}
	for _, d := range pr.docs {
		id := d.ID()
		seen[id] = true
		after := pr.sources[id]
		ch := CandidateChange{Change: "added", Kind: string(d.Kind()), Name: d.Name(), ID: id, Title: titleOf(d), After: &after, AfterHash: TextHash(after)}
		if b, ok := baseByID[id]; ok {
			if jsonEqual(b.doc.JSON, d.JSON) {
				continue
			}
			before := base.Sources[id]
			ch.Change, ch.Before = "modified", &before
		}
		c.Changes = append(c.Changes, ch)
	}
	for _, b := range baseItems {
		if !seen[b.id] {
			before := base.Sources[b.id]
			c.Changes = append(c.Changes, CandidateChange{Change: "removed", Kind: b.kind, Name: b.name, ID: b.id, Title: titleOf(b.doc), Before: &before})
		}
	}
	sort.Slice(c.Changes, func(i, j int) bool {
		if c.Changes[i].Kind != c.Changes[j].Kind {
			return c.Changes[i].Kind < c.Changes[j].Kind
		}
		return c.Changes[i].Name < c.Changes[j].Name
	})
	// 可被依赖的项：新增项，以及修改的对象。已存在的资源按名字引用总能解析到基线版本；只有对象的修改可能
	// 新增引用方用到的字段（审批条件、表单 / 视图列、角色字段权限、反向关系），因此引用方依赖修改的对象，
	// 而不依赖修改的审批、角色、动作等（第 17.3 节 e2e 13：只接受字段项时不连带审批项）。
	present := map[string]bool{}
	for _, ch := range c.Changes {
		if ch.Change == "added" || (ch.Change == "modified" && ch.Kind == string(dsl.KindObject)) {
			present[ch.Kind+"/"+ch.Name] = true
		}
	}
	candRefs, baseRefs := dsl.References(pr.docs), dsl.References(baseDocs)
	for i := range c.Changes {
		ch := &c.Changes[i]
		self := ch.Kind + "/" + ch.Name
		ch.Requires = []string{}
		if ch.Change != "removed" {
			for _, k := range candRefs[self] {
				if present[k] {
					ch.Requires = append(ch.Requires, k)
				}
			}
			continue
		}
		for _, other := range c.Changes {
			ok := other.Kind+"/"+other.Name != self && other.Change != "added"
			if ok && containsStr(baseRefs[other.Kind+"/"+other.Name], self) {
				ch.Requires = append(ch.Requires, other.Kind+"/"+other.Name)
			}
		}
	}
	return c
}

// titleOf 返回资源的 metadata.title。
func titleOf(d *dsl.Document) string {
	m, _ := d.Value.(map[string]any)
	md, _ := m["metadata"].(map[string]any)
	t, _ := md["title"].(string)
	return t
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// SaveDraftWith 保存草稿（第 5.17 节）：整份（Source）或按资源（Resources / Remove，基线为当前草稿，无草稿时为发布版本）；
// IfContentHash 与基线哈希不一致时返回 conflict，不保存。语法错误不保存；语义错误随结果返回（Valid = false）。
func (s *Service) SaveDraftWith(ctx context.Context, key string, actor uuid.UUID, in SaveInput) (*SaveResult, error) {
	byResource := len(in.Resources) > 0 || len(in.Remove) > 0 || len(in.Patches) > 0 || len(in.Renames) > 0
	switch {
	case in.Source != "" && byResource:
		return nil, contract.Errorf(contract.CodeInvalidInput, "source 与 resources / remove / patches 不能同时提供")
	case in.Source == "" && !byResource:
		return nil, contract.Errorf(contract.CodeInvalidInput, "必须提供 source 或 resources / remove / patches")
	}
	var res *SaveResult
	err := s.rw(ctx, key, actor, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		if err := lockDraft(ctx, tx, key); err != nil {
			return err
		}
		base, err := baseline(ctx, tx, n)
		if err != nil {
			return err
		}
		if err := checkHash(in.IfContentHash, base); err != nil {
			return err
		}
		src := in.Source
		if byResource {
			if src, err = s.applyEdit(sourceOf(base), in.Resources, in.Remove, in.Patches); err != nil {
				return err
			}
			if src, err = s.applyRenames(ctx, tx, n, key, src, in.Renames); err != nil {
				return err
			}
		}
		res, err = s.saveSource(ctx, tx, n, key, actor, src)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// saveSource 预处理、校验并写入草稿。
func (s *Service) saveSource(ctx context.Context, tx pgx.Tx, n store.AppNames, key string, actor uuid.UUID, src string) (*SaveResult, error) {
	pr, err := s.prepare([]byte(src))
	if err != nil {
		return nil, err
	}
	st, err := sysdb.GetState(ctx, tx, n)
	if err != nil {
		return nil, err
	}
	r, err := s.validateDocs(ctx, tx, n, key, pr.docs, pr.ds)
	if err != nil {
		return nil, err
	}
	res := &SaveResult{ContentHash: pr.hash, AssignedIDs: pr.assigned, Valid: r.OK(), Diagnostics: r.Diagnostics}
	v := &sysdb.Version{ParentNo: st.PublishedVersionNo, Content: pr.content, Sources: pr.sources, ContentHash: pr.hash,
		UpdatedBy: actor, UpdatedAt: s.d.Now()}
	if err := sysdb.SaveDraft(ctx, tx, n, v); err != nil {
		return nil, err
	}
	res.ID, res.UpdatedAt = v.ID, v.UpdatedAt
	if res.Valid { // 有效草稿：同一事务中去抖入队测试环境同步（第 6.20.2 节）
		if res.TestEnvSyncQueued, err = s.enqueueTestSyncIfExists(ctx, tx, n, actor); err != nil {
			return nil, err
		}
	}
	if res.Diagnostics == nil {
		res.Diagnostics = dsl.Diagnostics{}
	}
	return res, nil
}

// RevertDraft 把草稿中的指定资源（稳定 ID 或 "<Kind>/<name>"）恢复为当前发布版本的内容，发布版本中不存在的资源从草稿删除
// （第 5.17 节 dsl.draft.revert）。草稿因此与发布版本完全相同时，草稿置为 discarded。没有草稿时返回 not_found。
func (s *Service) RevertDraft(ctx context.Context, key string, actor uuid.UUID, refs []string, ifContentHash string) (*SaveResult, error) {
	if len(refs) == 0 {
		return nil, contract.Errorf(contract.CodeInvalidInput, "resources 不能为空")
	}
	var res *SaveResult
	err := s.rw(ctx, key, actor, func(ctx context.Context, tx pgx.Tx, n store.AppNames) error {
		if err := lockDraft(ctx, tx, key); err != nil {
			return err
		}
		d, err := sysdb.GetDraft(ctx, tx, n)
		if err != nil {
			return mapNotFound(err, "草稿")
		}
		if err := checkHash(ifContentHash, d); err != nil {
			return err
		}
		pub, err := published(ctx, tx, n)
		if err != nil {
			return err
		}
		items, pubItems := itemsOf(sourceOf(d)), itemsOf(sourceOf(pub))
		for _, ref := range refs {
			pi, di := find(pubItems, ref), find(items, ref)
			if pi >= 0 && di < 0 {
				di = find(items, pubItems[pi].id)
			}
			if di < 0 && pi >= 0 {
				di = find(items, pubItems[pi].key())
			}
			switch {
			case pi < 0 && di < 0:
				return contract.Errorf(contract.CodeInvalidInput, "资源 %s 不在草稿与发布版本中", ref)
			case pi < 0:
				items = append(items[:di], items[di+1:]...)
			case di < 0:
				items = append(items, pubItems[pi])
			default:
				items[di] = pubItems[pi]
			}
		}
		src := joinItems(items)
		pr, err := s.prepare([]byte(src))
		if err != nil {
			return err
		}
		if pub != nil && pr.hash == pub.ContentHash {
			if err := sysdb.DiscardDraft(ctx, tx, n, actor, s.d.Now()); err != nil {
				return err
			}
			queued, err := s.enqueueTestSyncIfExists(ctx, tx, n, actor) // 测试环境回到发布版本
			if err != nil {
				return err
			}
			res = &SaveResult{ID: d.ID, ContentHash: pr.hash, UpdatedAt: s.d.Now(), Valid: true, Diagnostics: dsl.Diagnostics{}, AssignedIDs: []dsl.AssignedID{},
				TestEnvSyncQueued: queued}
			return nil
		}
		res, err = s.saveSource(ctx, tx, n, key, actor, src)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}
