// Port of DSH packages/account/deepseek-account/src/notifications.ts.
//
// Validated, localized notification queries through the account API.

package deepseekaccount

import (
	"context"
	"encoding/json"
)

// parseAction is the zod `action` schema.
func parseAction(raw json.RawMessage, path []any) (AccountNotificationAction, []issue) {
	at := func(rest ...any) []any { return append(append([]any{}, path...), rest...) }
	fields, ok := object(raw)
	if !ok {
		return AccountNotificationAction{}, []issue{{Path: at(), Code: "invalid_type"}}
	}
	var out AccountNotificationAction
	var issues []issue
	if out.Label, ok = str(fields["label"]); !ok {
		issues = append(issues, issue{Path: at("label"), Code: "invalid_type"})
	}
	if out.Style, ok = str(fields["style"]); !ok || (out.Style != "primary" && out.Style != "secondary") {
		issues = append(issues, issue{Path: at("style"), Code: "invalid_value"})
	}
	target, ok := object(fields["target"])
	if !ok {
		issues = append(issues, issue{Path: at("target"), Code: "invalid_type"})
		return out, issues
	}
	kind, _ := str(target["type"])
	switch kind {
	case "app_route":
		if name, ok := str(target["name"]); !ok || name != "account" {
			issues = append(issues, issue{Path: at("target", "name"), Code: "invalid_value"})
		}
		out.Target = AccountNotificationTarget{Type: kind, Name: "account"}
	case "dismiss":
		out.Target = AccountNotificationTarget{Type: kind}
	default:
		issues = append(issues, issue{Path: at("target", "type"), Code: "invalid_union"})
	}
	return out, issues
}

// parseNotification is the zod `notification` schema projected to the
// client shape.
func parseNotification(raw json.RawMessage) (AccountNotification, []issue) {
	fields, ok := object(raw)
	if !ok {
		return AccountNotification{}, []issue{typeIssue()}
	}
	var out AccountNotification
	var issues []issue
	if out.ID, ok = str(fields["id"]); !ok {
		issues = append(issues, typeIssue("id"))
	}
	if created, ok := str(fields["created_at"]); !ok {
		issues = append(issues, typeIssue("created_at"))
	} else if !isoDatetimeOffset.MatchString(created) {
		issues = append(issues, issue{Path: []any{"created_at"}, Code: "invalid_format"})
	} else {
		out.CreatedAt = created
	}
	switch until, ok := nullableString(fields["display_until"]); {
	case !ok || absent(fields["display_until"]):
		issues = append(issues, typeIssue("display_until"))
	case until != nil && !isoDatetimeOffset.MatchString(*until):
		issues = append(issues, issue{Path: []any{"display_until"}, Code: "invalid_format"})
	default:
		out.DisplayUntil = until
	}
	if out.Title, ok = str(fields["title"]); !ok {
		issues = append(issues, typeIssue("title"))
	}
	if out.Body, ok = str(fields["body"]); !ok {
		issues = append(issues, typeIssue("body"))
	}
	actions, ok := array(fields["actions"])
	if !ok {
		issues = append(issues, typeIssue("actions"))
	}
	out.Actions = make([]AccountNotificationAction, 0, len(actions))
	for index, item := range actions {
		action, actionIssues := parseAction(item, []any{"actions", index})
		issues = append(issues, actionIssues...)
		out.Actions = append(out.Actions, action)
	}
	if data := fields["data"]; present(data) {
		out.Data = append(json.RawMessage(nil), data...)
	}
	return out, issues
}

func parseNotificationOrReject(raw json.RawMessage) (AccountNotification, error) {
	value, issues := parseNotification(raw)
	if issues != nil {
		return AccountNotification{}, notificationSchemaRejected(issues)
	}
	return value, nil
}

func notificationSchemaRejected(issues []issue) error {
	reportError("[deepseek-account] notification schema rejected", map[string]any{"issues": issues})
	return NewPlatformAuthError(ErrorProtocol)
}

// readNotifications reads unconsumed notifications for one captured account
// credential: supported notifications in server order and the next query
// delay in seconds. Malformed entries are skipped, while HTTP and
// list-envelope failures reject.
func readNotifications(ctx context.Context, origin, token string, headers map[string]string) (AccountNotificationBatch, error) {
	raw, err := requestNotifications(ctx, origin, token, headers)
	if err != nil {
		return AccountNotificationBatch{}, err
	}
	fields, ok := object(raw)
	if !ok {
		return AccountNotificationBatch{}, notificationSchemaRejected([]issue{typeIssue()})
	}
	var issues []issue
	next, ok := number(fields["next_poll_after"])
	if !ok {
		issues = append(issues, typeIssue("next_poll_after"))
	} else if next <= 0 {
		issues = append(issues, issue{Path: []any{"next_poll_after"}, Code: "too_small"})
	} else if next > 2_147_483_647/1_000.0 {
		issues = append(issues, issue{Path: []any{"next_poll_after"}, Code: "too_big"})
	}
	entries, ok := array(fields["notifications"])
	if !ok {
		issues = append(issues, typeIssue("notifications"))
	}
	if issues != nil {
		return AccountNotificationBatch{}, notificationSchemaRejected(issues)
	}
	batch := AccountNotificationBatch{NextPollAfterSeconds: next, Notifications: []AccountNotification{}}
	for index, entry := range entries {
		value, entryIssues := parseNotification(entry)
		if entryIssues != nil {
			reportError("[deepseek-account] skipping unsupported notification", map[string]any{"index": index, "issues": entryIssues})
			continue
		}
		batch.Notifications = append(batch.Notifications, value)
	}
	return batch, nil
}

// readNotificationContent reads localized content without changing
// notification consumption; mismatched IDs and malformed responses reject.
func readNotificationContent(ctx context.Context, origin, token string, id AccountNotificationID, headers map[string]string) (AccountNotification, error) {
	raw, err := requestNotificationContent(ctx, origin, token, id, headers)
	if err != nil {
		return AccountNotification{}, err
	}
	value, err := parseNotificationOrReject(raw)
	if err != nil {
		return AccountNotification{}, err
	}
	if value.ID != id {
		return AccountNotification{}, NewPlatformAuthError(ErrorProtocol)
	}
	return value, nil
}

// sendNotificationEvent reports an interaction; the response's consumption
// decision never closes the local card.
func sendNotificationEvent(ctx context.Context, origin, token string, id AccountNotificationID, event AccountNotificationEvent, headers map[string]string) error {
	raw, err := requestNotificationEvent(ctx, origin, token, id, event, headers)
	if err != nil {
		return err
	}
	fields, ok := object(raw)
	if !ok {
		return notificationSchemaRejected([]issue{typeIssue()})
	}
	if _, ok := boolean(fields["acked"]); !ok {
		return notificationSchemaRejected([]issue{typeIssue("acked")})
	}
	return nil
}
