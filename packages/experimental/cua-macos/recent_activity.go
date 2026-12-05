// Port of DSH packages/experimental/cua-macos/src/recent-activity.ts: window
// activity notices for an already scheduled model step.

package cuamacos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	coreagent "github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	"github.com/zeokeel/zeokeel/packages/experimental/cua"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

var (
	// activityWindowID is the helper's decimal window identifier.
	activityWindowID = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)
	// activityReceipt is a reply's observation counter.
	activityReceipt = regexp.MustCompile(`^[0-9]{1,20}$`)
)

// activityRow is one reported window.
type activityRow struct {
	windowID   string
	source     string
	ageSeconds int64
}

// parseActivityRows validates the helper result as DSH's strict
// `z.array(z.object({ windowId, source, ageSeconds }).strict())`.
func parseActivityRows(raw json.RawMessage) ([]activityRow, error) {
	var values []map[string]any
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, cua.NewNativeError("NATIVE_PROTOCOL", "Invalid window activity", err)
	}
	rows := make([]activityRow, 0, len(values))
	for _, value := range values {
		windowID, idOK := value["windowId"].(string)
		source, sourceOK := value["source"].(string)
		age, ageOK := value["ageSeconds"].(float64)
		if len(value) != 3 || !idOK || !activityWindowID.MatchString(windowID) || !sourceOK ||
			(source != "agent" && source != "external-input") || !ageOK || age < 0 || age != math.Trunc(age) || age > 1<<53-1 {
			return nil, cua.NewNativeError("NATIVE_PROTOCOL", "Invalid window activity", nil)
		}
		rows = append(rows, activityRow{windowID: windowID, source: source, ageSeconds: int64(age)})
	}
	return rows, nil
}

// windowObservations are one application's latest observation counters in
// first-observation order (DSH Map).
type windowObservations struct {
	order []string
	since map[string]string
}

// appObservations is one observed application.
type appObservations struct {
	handle  cua.CuaAppHandle
	windows *windowObservations
}

// activityWatches is one session's observation state.
type activityWatches struct {
	client *cua.NativeClient
	access *cua.ApplicationAccess
	apps   []*appObservations
}

// app returns the observations of one application, or nil.
func (w *activityWatches) app(handle cua.CuaAppHandle) *appObservations {
	for _, app := range w.apps {
		if app.handle == handle {
			return app
		}
	}
	return nil
}

// WatchWindowActivity collects recent input on a naturally scheduled model
// step during the observing turn. ctx is the provider owning the listeners;
// the result is the backend's window-read callback for an authorized
// connection.
func WatchWindowActivity(ctx cordis.Context) func(cua.CuaWindowRead) func(json.RawMessage) {
	var mu sync.Mutex
	watches := map[*session.Session]*activityWatches{}
	_, _ = session.OnEvent(ctx, func(owner *session.Session, event session.SessionEvent) {
		if owner == nil || event.Type != session.EventTurnEnd {
			return
		}
		mu.Lock()
		watch := watches[owner]
		delete(watches, owner)
		mu.Unlock()
		if watch != nil && !watch.client.Disposed() {
			// DSH starts the cleanup request without awaiting it.
			go func() {
				if _, err := watch.client.RequestCleanup("clearWindowActivity", map[string]any{}); err != nil {
					ctx.Logger().Warn("Could not clear window activity at turn end: "+err.Error(), nil)
				}
			}()
		}
	})
	if _, err := coreagent.OnPreStepPrepend(ctx, func(c context.Context, payload coreagent.PreStepPayload, next func() (coreagent.PreStepDecision, error)) (coreagent.PreStepDecision, error) {
		decision, err := next()
		if err != nil || decision.Kind == coreagent.DecisionReject || payload.Agent == nil {
			return decision, err
		}
		owner := payload.Agent.Session()
		mu.Lock()
		watch := watches[owner]
		var apps []appObservations
		if watch != nil {
			for _, app := range watch.apps {
				copied := &windowObservations{order: append([]string(nil), app.windows.order...), since: map[string]string{}}
				for id, since := range app.windows.since {
					copied.since[id] = since
				}
				apps = append(apps, appObservations{handle: app.handle, windows: copied})
			}
		}
		mu.Unlock()
		if watch == nil || watch.client.Disposed() {
			return decision, nil
		}
		lines := []string{}
		for _, app := range apps {
			observations := map[string]any{}
			for _, id := range app.windows.order {
				observations[id] = app.windows.since[id]
			}
			rows, readErr := func() ([]activityRow, error) {
				raw, err := cua.ReadCached[json.RawMessage](watch.access, watch.client, app.handle, c, func(authorized context.Context) (json.RawMessage, error) {
					return watch.client.Request(authorized, "takeWindowActivity", map[string]any{
						"appHandle": string(app.handle), "observations": observations,
					}, "")
				})
				if err != nil {
					return nil, err
				}
				rows, err := parseActivityRows(raw)
				if err != nil {
					return nil, err
				}
				for _, row := range rows {
					if _, known := app.windows.since[row.windowID]; !known {
						return nil, cua.NewNativeError("NATIVE_PROTOCOL", "Unrequested window activity", nil)
					}
				}
				return rows, nil
			}()
			if readErr != nil {
				if c.Err() != nil {
					return decision, nil
				}
				ctx.Logger().Warn("Could not check recent window activity: "+describeError(readErr), nil)
				continue
			}
			for _, row := range rows {
				actor := "a user or an automated program"
				if row.source == "agent" {
					actor = "another agent"
				}
				elapsed := "less than a second"
				if row.ageSeconds > 0 {
					unit := "seconds"
					if row.ageSeconds == 1 {
						unit = "second"
					}
					elapsed = strconv.FormatInt(row.ageSeconds, 10) + " " + unit
				}
				lines = append(lines, fmt.Sprintf("Activity from %s was last detected on window %s, %s ago.", actor, row.windowID, elapsed))
			}
		}
		mu.Lock()
		current := watches[owner]
		mu.Unlock()
		if len(lines) == 0 || c.Err() != nil || current != watch {
			return decision, nil
		}
		text := strings.Join(append(append([]string{"<system-reminder>"}, lines...), "Your actions may have been influenced.", "</system-reminder>"), "\n")
		message := llm.CreateUserMessage([]llm.ContentBlock{llm.TextBlock(text)}, llm.MessageSource{
			Kind: "cua-activity",
			Raw:  json.RawMessage(`{"kind":"cua-activity","form":"notice","summary":"Computer use activity update"}`),
		})
		decision.Messages = append(append([]llm.Message(nil), decision.Messages...), message)
		return decision, nil
	}); err != nil {
		ctx.Logger().Warn("Could not install the window activity watcher: "+err.Error(), nil)
		return nil
	}
	return func(read cua.CuaWindowRead) func(json.RawMessage) {
		owner := read.Agent.Session()
		mu.Lock()
		watch := watches[owner]
		if watch == nil || watch.client != read.Client {
			watch = &activityWatches{client: read.Client, access: read.Access}
			watches[owner] = watch
		}
		mu.Unlock()
		return func(reply json.RawMessage) {
			var receipt map[string]any
			if err := json.Unmarshal(reply, &receipt); err != nil {
				return
			}
			since, ok := receipt["activityObservedAt"].(string)
			if !ok || !activityReceipt.MatchString(since) {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			app := watch.app(read.AppHandle)
			if app == nil {
				watch.apps = append(watch.apps, &appObservations{handle: read.AppHandle,
					windows: &windowObservations{order: []string{read.WindowID}, since: map[string]string{read.WindowID: since}}})
				return
			}
			previous, exists := app.windows.since[read.WindowID]
			if !exists {
				app.windows.order = append(app.windows.order, read.WindowID)
				app.windows.since[read.WindowID] = since
			} else if compareDecimal(since, previous) > 0 {
				app.windows.since[read.WindowID] = since
			}
		}
	}
}

// describeError renders a warning cause the way `%s` prints an Error.
func describeError(err error) string {
	var native *cua.NativeError
	if errors.As(err, &native) {
		return "NativeError: " + native.Error()
	}
	return err.Error()
}

// compareDecimal compares two non-negative decimal strings numerically
// (DSH BigInt comparison).
func compareDecimal(left, right string) int {
	left = strings.TrimLeft(left, "0")
	right = strings.TrimLeft(right, "0")
	if len(left) != len(right) {
		if len(left) < len(right) {
			return -1
		}
		return 1
	}
	return strings.Compare(left, right)
}
