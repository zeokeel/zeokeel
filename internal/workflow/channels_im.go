package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/outbound/imapi"
	"github.com/zeokeel/zeokeel/internal/run"
	"github.com/zeokeel/zeokeel/internal/workflow/queue"
)

// 个人工作通知（ADR-084）：notify.deliver 写入站内通知后，为开启了工作通知的企业微信、钉钉、飞书身份提供方
// 各入队一个 notify.im 任务，推送给本通知中在该 IdP 有 im_user_id 的接收人。站内通知始终写入，IM 推送失败
// 只影响推送本身（接收人仍可在站内通知中看到）。

// KindNotifyIM 向一个 IM 身份提供方推送一条个人工作通知。
const KindNotifyIM = "notify.im"

// imMaxRounds 是部分接收人失败时另起任务补发的最多轮数。
const imMaxRounds = 5

// imFeishuConcurrency 是飞书逐人发送的并发上限。
const imFeishuConcurrency = 5

// IMTarget 是一个开启了工作通知的 IM 身份提供方（platform 实现，cmd/zeokeel 适配）。Secret 已解密，只在内存。
type IMTarget struct {
	IdPID, Kind, ClientID, AgentID, Domain, Secret string
	Kinds                                          []string             // 推送的通知类别
	Users                                          map[uuid.UUID]string // 平台用户 → im_user_id
}

func (t IMTarget) wants(kind string) bool { return slices.Contains(t.Kinds, kind) }

// IMDirectory 返回给定用户所在的、开启了工作通知的 IM 身份提供方（只含在职、有 im_user_id 的用户）。
type IMDirectory interface {
	IMTargets(ctx context.Context, users []uuid.UUID) ([]IMTarget, error)
}

type imPayload struct {
	IdP   string          `json:"idp"`
	Users []uuid.UUID     `json:"users"`
	Kind  string          `json:"kind"`
	Title string          `json:"title"`
	Body  string          `json:"body,omitempty"`
	Link  json.RawMessage `json:"link,omitempty"`
	Round int             `json:"round,omitempty"`
}

type imResult struct {
	Sent    int      `json:"sent"`
	Invalid []string `json:"invalid,omitempty"`
	Failed  []string `json:"failed,omitempty"`
	Retry   string   `json:"retryJob,omitempty"`
	Error   string   `json:"error,omitempty"`
}

func (e *Engine) imEnabled() bool {
	return e.d.IM != nil && e.d.IMClients != nil && e.d.PublicURL != ""
}

// imTargets 读取通知接收人所在的工作通知目标（只保留该类别需要推送的）。
func (e *Engine) imTargets(ctx context.Context, n Notification) ([]IMTarget, error) {
	if !e.imEnabled() || len(n.Users) == 0 {
		return nil, nil
	}
	ts, err := e.d.IM.IMTargets(ctx, n.Users)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ts, func(t IMTarget) bool { return !t.wants(n.Kind) || len(t.Users) == 0 }), nil
}

// enqueueIMPushes 在 notify.deliver 的平台事务中为每个目标入队 notify.im（unique_key = <通知任务 ID>:im:<IdP>）。
func enqueueIMPushes(ctx context.Context, tx pgx.Tx, keyPrefix string, n Notification, targets []IMTarget) error {
	for _, t := range targets {
		users := make([]uuid.UUID, 0, len(t.Users))
		for u := range t.Users {
			users = append(users, u)
		}
		slices.SortFunc(users, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
		b, _ := json.Marshal(imPayload{IdP: t.IdPID, Users: users, Kind: n.Kind, Title: n.Title, Body: n.Body, Link: n.Link})
		if _, _, err := queue.Enqueue(ctx, tx, queue.NewJob{Queue: queue.QueueDefault, Kind: KindNotifyIM, AppKey: n.App, Payload: b,
			UniqueKey: keyPrefix + ":im:" + t.IdPID}); err != nil {
			return fmt.Errorf("入队工作通知: %w", err)
		}
	}
	return nil
}

// handleIMPush 推送一条工作通知。网络错误、HTTP 非 2xx、令牌过期等可重试错误：一个都没发出时按任务重试；
// 部分已发出时为其余接收人另起任务（最多 imMaxRounds 轮），不重复发送。单人错误（用户不存在、不可见）不重试，记录在结果中。
func (e *Engine) handleIMPush(ctx context.Context, j *queue.Job) (queue.Outcome, error) {
	var p imPayload
	if err := decodePayload(j, &p); err != nil {
		return queue.Outcome{}, err
	}
	if !e.imEnabled() {
		return queue.Outcome{}, nil
	}
	ts, err := e.d.IM.IMTargets(ctx, p.Users)
	if err != nil {
		return queue.Outcome{}, fmt.Errorf("读取工作通知目标: %w", err)
	}
	i := slices.IndexFunc(ts, func(t IMTarget) bool { return t.IdPID == p.IdP })
	if i < 0 || !ts[i].wants(p.Kind) {
		return imOutcome(imResult{}), nil // 已关闭工作通知或接收人已不可推送
	}
	t := ts[i]
	byIM := map[string]uuid.UUID{}
	var ims []string
	for _, u := range p.Users {
		if id, ok := t.Users[u]; ok && byIM[id] == uuid.Nil {
			byIM[id] = u
			ims = append(ims, id)
		}
	}
	card := imapi.Card{Title: p.Title, Body: p.Body, URL: NotificationURL(e.d.PublicURL, p.Link), Button: "查看"}
	sent, invalid, failed, lastErr := e.imSend(ctx, t, ims, card)
	res := imResult{Sent: len(sent), Invalid: invalid}
	if len(failed) == 0 {
		return imOutcome(res), nil
	}
	if len(sent) == 0 {
		return queue.Outcome{}, fmt.Errorf("推送工作通知（%s）: %w", t.Kind, lastErr)
	}
	res.Failed, res.Error = failed, lastErr.Error()
	if p.Round+1 >= imMaxRounds {
		e.d.Logger.Warn("工作通知部分接收人多次失败，不再补发", "job", j.ID, "idp", t.IdPID, "failed", len(failed))
		return imOutcome(res), nil
	}
	retry := p
	retry.Round++
	retry.Users = nil
	for _, id := range failed {
		retry.Users = append(retry.Users, byIM[id])
	}
	b, _ := json.Marshal(retry)
	err = e.q.InTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		id, _, err := queue.Enqueue(ctx, tx, queue.NewJob{Queue: queue.QueueDefault, Kind: KindNotifyIM, AppKey: j.AppKey, Payload: b,
			RunAt: e.d.Now().Add(time.Minute), UniqueKey: j.ID.String() + ":retry"})
		res.Retry = id.String()
		return err
	})
	if err != nil {
		return queue.Outcome{}, fmt.Errorf("入队补发任务: %w", err)
	}
	return imOutcome(res), nil
}

func imOutcome(r imResult) queue.Outcome {
	b, _ := json.Marshal(r)
	return queue.Outcome{Result: b}
}

// imSend 按厂商发送：企业微信每批 1000 人、钉钉每批 100 人、飞书逐人（并发 ≤ 5）。
// 返回已发出、无效（单人错误）与可重试失败的 im_user_id，以及最后一个可重试错误。
func (e *Engine) imSend(ctx context.Context, t IMTarget, ims []string, card imapi.Card) (sent, invalid, failed []string, lastErr error) {
	c := e.d.IMClients
	permanent := func(err error) bool {
		var ae *imapi.APIError
		return errors.As(err, &ae) && ae.Permanent()
	}
	switch t.Kind {
	case imapi.VendorWeCom:
		for _, batch := range contract.ChunkStrings(ims, 1000) {
			bad, err := c.WeCom.SendCard(ctx, t.ClientID, t.Secret, t.AgentID, batch, card)
			switch {
			case err == nil:
				invalid = append(invalid, bad...)
				sent = append(sent, slices.DeleteFunc(slices.Clone(batch), func(s string) bool { return slices.Contains(bad, s) })...)
			case permanent(err):
				invalid = append(invalid, batch...)
			default:
				failed, lastErr = append(failed, batch...), err
			}
		}
	case imapi.VendorDingTalk:
		for _, batch := range contract.ChunkStrings(ims, 100) {
			err := c.DingTalk.SendWorkNotice(ctx, t.ClientID, t.Secret, t.AgentID, batch, card)
			switch {
			case err == nil:
				sent = append(sent, batch...)
			case permanent(err):
				invalid = append(invalid, batch...)
			default:
				failed, lastErr = append(failed, batch...), err
			}
		}
	case imapi.VendorFeishu:
		var mu sync.Mutex
		sem := make(chan struct{}, imFeishuConcurrency)
		g, gctx := run.WithContext(ctx)
		for _, id := range ims {
			g.Go("notify.im.feishu", func(context.Context) error {
				sem <- struct{}{}
				defer func() { <-sem }()
				err := c.Feishu.SendCard(gctx, t.Domain, t.ClientID, t.Secret, id, card)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					sent = append(sent, id)
				case permanent(err):
					invalid = append(invalid, id)
				default:
					failed, lastErr = append(failed, id), err
				}
				return nil
			})
		}
		_ = g.Wait()
		slices.Sort(sent)
		slices.Sort(invalid)
		slices.Sort(failed)
	default:
		return nil, ims, nil, nil
	}
	return sent, invalid, failed, lastErr
}

var linkName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// encodeURIComponent 与 JavaScript 的同名函数一致（与前端 notificationPath 的编码相同）。
func encodeURIComponent(s string) string {
	const keep = "-_.!~*'()"
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(keep, c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// NotificationURL 把通知链接（第 4.5.5 节）转为站点地址，规则与前端 notificationPath 相同（共用 test/fixtures/notification_links.json）：
// 审批 → /a/<app>/approvals?instance=<id>；记录 → /a/<app>/objects/<object>/<id>；只有对象 → 列表；只有应用 → 应用首页；
// 无链接或结构不合法 → 我的通知。移动设备打开 /a/* 时由站点转到移动端（第 12.6 节）。
func NotificationURL(publicURL string, link json.RawMessage) string {
	base := strings.TrimRight(publicURL, "/")
	fallback := base + "/me/notifications"
	var l struct {
		App    any `json:"app"`
		Object any `json:"object"`
		ID     any `json:"id"`
		Page   any `json:"page"`
	}
	if len(link) == 0 || json.Unmarshal(link, &l) != nil {
		return fallback
	}
	if page, ok := l.Page.(string); ok {
		if p := pageLinkPath(link, page); p != "" {
			return base + p
		}
		return fallback
	}
	app, _ := l.App.(string)
	if !linkName.MatchString(app) {
		return fallback
	}
	site := base + "/a/" + encodeURIComponent(app)
	object, _ := l.Object.(string)
	id, _ := l.ID.(string)
	switch {
	case object == "":
		return site
	case !linkName.MatchString(object):
		return fallback
	case object == "approval":
		if id == "" {
			return site + "/approvals"
		}
		return site + "/approvals?instance=" + encodeURIComponent(id)
	case id == "":
		return site + "/objects/" + encodeURIComponent(object)
	}
	return site + "/objects/" + encodeURIComponent(object) + "/" + encodeURIComponent(id)
}

var linkTab = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// pageLinkPath 把平台页面链接（{"page": …}，ADR-245）转为站内路径；未知页面返回空串。规则与前端 notificationPath 相同。
func pageLinkPath(link json.RawMessage, page string) string {
	var l struct {
		Conversation any `json:"conversation"`
		Task         any `json:"task"`
		ID           any `json:"id"`
		Tab          any `json:"tab"`
	}
	_ = json.Unmarshal(link, &l)
	str := func(v any) string { s, _ := v.(string); return s }
	switch page {
	case "assistant":
		conv, task := str(l.Conversation), str(l.Task)
		switch {
		case conv != "" && task != "":
			return "/assistant/c/" + encodeURIComponent(conv) + "?task=" + encodeURIComponent(task)
		case conv != "":
			return "/assistant/c/" + encodeURIComponent(conv)
		case task != "":
			return "/assistant/tasks/" + encodeURIComponent(task)
		}
		return "/assistant"
	case "confirm":
		if id := str(l.ID); id != "" {
			return "/confirm/" + encodeURIComponent(id)
		}
		return "/todo"
	case "todo":
		return "/todo"
	case "me_usage":
		return "/me/usage"
	case "me_tokens":
		return "/me/api-tokens"
	case "admin_billing":
		if tab := str(l.Tab); linkTab.MatchString(tab) {
			return "/admin/billing?tab=" + tab
		}
		return "/admin/billing"
	case "admin_handover":
		return "/admin/handover"
	case "admin_clients":
		return "/admin/oauth-clients"
	case "admin_connectors":
		return "/admin/integrations/connectors"
	case "assistant_files":
		return "/assistant/files"
	case "assistant_routines":
		return "/assistant/routines"
	}
	return ""
}
