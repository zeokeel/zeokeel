// Port of DSH packages/experimental/cua/src/application-access.ts.
//
// Application consent checked before native observations and input.

package cua

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/agent"
	"github.com/zeokeel/zeokeel/packages/core/session"
	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// ApplicationAuthorizationResultSchema is the native identity admitted
// before any application observation or input (DSH
// `ApplicationAuthorizationResult`).
var ApplicationAuthorizationResultSchema = zObject(
	"id", zStr().Regex(`^[a-f0-9]{64}$`),
	"name", zStr(), "executablePath", zOptional(zStr().Min(1)), "persistable", zBool(),
	"iconPath", zOptional(zStr().Min(1)),
	"attributes", zOptional(zRecord(zStr().Min(1), zArray(zStr().Min(1))).Refine(func(attributes *jsonObject) string {
		if attributes.Has("cua.id") {
			return "cua.id is assigned by the Host"
		}
		return ""
	})),
)

// ApplicationAuthorization is a parsed ApplicationAuthorizationResult.
type ApplicationAuthorization struct {
	CuaApplicationGrant
	Persistable bool
	Attributes  ApplicationAttributes
}

func (a ApplicationAuthorization) identity() ApplicationIdentity {
	return ApplicationIdentity{ID: a.ID, Attributes: a.Attributes}
}

// parseApplicationAuthorization admits an untrusted authorization record.
func parseApplicationAuthorization(value any) (ApplicationAuthorization, error) {
	parsed, err := zParse(ApplicationAuthorizationResultSchema, value)
	if err != nil {
		return ApplicationAuthorization{}, err
	}
	object := parsed.(*jsonObject)
	str := func(key string) string { v, _ := object.Get(key); s, _ := v.(string); return s }
	persistable, _ := object.Get("persistable")
	out := ApplicationAuthorization{
		CuaApplicationGrant: CuaApplicationGrant{ID: CuaApplicationId(str("id")), Name: str("name"),
			ExecutablePath: str("executablePath"), IconPath: str("iconPath")},
		Persistable: persistable == true,
	}
	if raw, ok := object.Get("attributes"); ok {
		attributes := newOrderedMap[[]string]()
		record := raw.(*jsonObject)
		for _, key := range record.Keys() {
			values, _ := record.Get(key)
			list := []string{}
			for _, v := range values.([]any) {
				list = append(list, v.(string))
			}
			attributes.Set(key, list)
		}
		out.Attributes = attributes
	}
	return out, nil
}

// parseApplicationID is `ApplicationAuthorizationResult.shape.id.parse`.
func parseApplicationID(id CuaApplicationId) (CuaApplicationId, error) {
	if _, err := zParse(zStr().Regex(`^[a-f0-9]{64}$`), string(id)); err != nil {
		return "", err
	}
	return id, nil
}

type selection struct {
	identity  CuaApplicationGrant
	scope     string // "session" | "persistent"
	sessionID session.SessionID
	revoked   float64
	revision  float64
	lifetime  controller
}

type clientSelections struct {
	agent   agent.Agent
	handles map[CuaAppHandle]*selection
}

type pendingSelection struct {
	attributes ApplicationAttributes
	done       chan struct{}
}

func (p *pendingSelection) attributesOf() ApplicationAttributes { return p.attributes }

type accessOperation struct {
	agent      agent.Agent
	client     *NativeClient
	identity   CuaApplicationGrant
	controller controller
	done       chan struct{}
}

// ApplicationAccess owns application consent and cancels operations when
// saved access is removed.
type ApplicationAccess struct {
	ctx   cordis.Context
	store *CuaPermissionStore

	mu         sync.Mutex
	clients    map[*NativeClient]*clientSelections
	active     map[*accessOperation]bool
	selections map[session.SessionID]*orderedMap[*pendingSelection]
	lifetime   controller
	disposal   *onceResult
}

type onceResult struct {
	done chan struct{}
	err  error
}

// NewApplicationAccess builds the consent owner; its disposal is tied to
// ctx.
func NewApplicationAccess(ctx cordis.Context, store *CuaPermissionStore) (*ApplicationAccess, error) {
	a := &ApplicationAccess{ctx: ctx, store: store, clients: map[*NativeClient]*clientSelections{},
		active: map[*accessOperation]bool{}, selections: map[session.SessionID]*orderedMap[*pendingSelection]{},
		lifetime: newController()}
	if _, err := ctx.EffectLabeled("cua-application-access.dispose", func() cordis.Effect {
		return cordis.Effect{func() { a.Dispose() }}
	}); err != nil {
		return nil, err
	}
	return a, nil
}

// Dispose cancels consent waits and joins owned operations.
func (a *ApplicationAccess) Dispose() {
	a.mu.Lock()
	if a.disposal != nil {
		done := a.disposal.done
		a.mu.Unlock()
		<-done
		return
	}
	a.disposal = &onceResult{done: make(chan struct{})}
	a.lifetime.abort(nil)
	var waits []chan struct{}
	for operation := range a.active {
		waits = append(waits, operation.done)
	}
	a.mu.Unlock()
	a.store.Drain()
	for _, done := range waits {
		<-done
	}
	a.mu.Lock()
	clear(a.clients)
	close(a.disposal.done)
	a.mu.Unlock()
}

// Status projects application decisions without requesting native
// permissions.
func (a *ApplicationAccess) Status() (CuaApplicationState, error) {
	return withState(a.store, a.lifetime.ctx, func(tx *PermissionTransaction) (CuaApplicationState, error) {
		out := CuaApplicationState{AllowedApps: []CuaApplicationGrant{}, BlockedApps: []CuaApplicationGrant{},
			PersistentAvailable: a.store.Persistent()}
		seen := map[CuaApplicationId]bool{}
		for _, key := range tx.State.Applications.Keys() {
			id := CuaApplicationId(key)
			if seen[id] {
				continue
			}
			group := matchingApplications(tx.State.Applications, ApplicationIdentity{ID: id})
			for _, member := range group {
				seen[member.ID] = true
			}
			var saved *CuaApplicationGrant
			for _, member := range group {
				if member.App.Always != nil {
					saved = member.App.Always
					break
				}
			}
			if saved != nil {
				out.AllowedApps = append(out.AllowedApps, *saved)
				continue
			}
		denied:
			for _, member := range group {
				for _, sessionID := range member.App.Sessions.Keys() {
					decision, _ := member.App.Sessions.Get(sessionID)
					if decision.Decision == "deny" {
						out.BlockedApps = append(out.BlockedApps, decision.Identity)
						break denied
					}
				}
			}
		}
		return out, nil
	})
}

// Revoke removes saved and session consent and joins affected native
// operations, including other processes' admitted operations.
func (a *ApplicationAccess) Revoke(id CuaApplicationId) error {
	if err := throwIfAborted(a.lifetime.ctx); err != nil {
		return err
	}
	id, err := parseApplicationID(id)
	if err != nil {
		return err
	}
	clients := map[*NativeClient]bool{}
	for _, client := range a.invalidate(id, nil) {
		clients[client] = true
	}
	members := map[CuaApplicationId]bool{id: true}
	for complete := false; !complete; {
		if _, err := withState(a.store, a.lifetime.ctx, func(tx *PermissionTransaction) (struct{}, error) {
			for _, member := range matchingApplications(tx.State.Applications, ApplicationIdentity{ID: id}) {
				members[member.ID] = true
			}
			return struct{}{}, nil
		}); err != nil {
			return err
		}
		sorted := make([]CuaApplicationId, 0, len(members))
		for member := range members {
			sorted = append(sorted, member)
			for _, client := range a.invalidate(member, nil) {
				clients[client] = true
			}
		}
		slices.Sort(sorted)
		complete, err = a.withApplications(sorted, func() (bool, error) {
			return withState(a.store, a.lifetime.ctx, func(tx *PermissionTransaction) (bool, error) {
				for _, match := range matchingApplications(tx.State.Applications, ApplicationIdentity{ID: id}) {
					if !members[match.ID] {
						return false, nil
					}
				}
				applications := tx.State.Applications.Clone()
				for _, member := range sorted {
					app, ok := applications.Get(string(member))
					if !ok {
						app = emptyPermission()
					}
					if app.Always != nil && !a.store.Persistent() {
						return false, errors.New("Application permissions cannot be saved in this composition")
					}
					next := app.clone()
					next.Always = nil
					next.Revoked = app.Revoked + 1
					for _, sessionID := range next.Sessions.Keys() {
						decision, _ := next.Sessions.Get(sessionID)
						decision.Decision = "deny"
						decision.Revision++
						next.Sessions.Set(sessionID, decision)
					}
					applications.Set(string(member), next)
				}
				state := tx.State
				state.Applications = applications
				return true, tx.Save(state)
			})
		})
		if err != nil {
			return err
		}
	}
	var errs []error
	var wg sync.WaitGroup
	var errMu sync.Mutex
	for client := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := client.Dispose(); err != nil {
				errMu.Lock()
				errs = append(errs, err)
				errMu.Unlock()
			}
		}()
	}
	a.mu.Lock()
	var waits []chan struct{}
	for operation := range a.active {
		if members[operation.identity.ID] {
			waits = append(waits, operation.done)
		}
	}
	a.mu.Unlock()
	for _, done := range waits {
		<-done
	}
	wg.Wait()
	if len(errs) > 0 {
		return &AggregateError{Message: "Application access was revoked, but helper cleanup failed", Errors: errs}
	}
	return nil
}

// RetryApproval clears refusals without granting access or restoring old
// handles.
func (a *ApplicationAccess) RetryApproval(id CuaApplicationId) error {
	id, err := parseApplicationID(id)
	if err != nil {
		return err
	}
	_, err = withState(a.store, a.lifetime.ctx, func(tx *PermissionTransaction) (struct{}, error) {
		applications := tx.State.Applications.Clone()
		changed := false
		for _, match := range matchingApplications(applications, ApplicationIdentity{ID: id}) {
			denied := false
			for _, sessionID := range match.App.Sessions.Keys() {
				decision, _ := match.App.Sessions.Get(sessionID)
				denied = denied || decision.Decision == "deny"
			}
			if !denied {
				continue
			}
			changed = true
			next := match.App.clone()
			for _, sessionID := range next.Sessions.Keys() {
				decision, _ := next.Sessions.Get(sessionID)
				if decision.Decision == "deny" {
					decision.Decision = "ask"
					decision.Revision++
					next.Sessions.Set(sessionID, decision)
				}
			}
			applications.Set(string(match.ID), next)
		}
		if changed {
			state := tx.State
			state.Applications = applications
			return struct{}{}, tx.Save(state)
		}
		return struct{}{}, nil
	})
	return err
}

func userQuestionCode(err error) string {
	var harness *dsherror.HarnessError
	if errors.As(err, &harness) && harness.Name == userquestions.ErrorName {
		return harness.Code
	}
	return ""
}

type authorizedRecord struct{ revoked, revision float64 }

// Select obtains consent for a freshly selected native handle. Free text
// never grants access; refusals reject before launch, AX, screenshots, or
// input.
func (a *ApplicationAccess) Select(owner agent.Agent, client *NativeClient, handle CuaAppHandle,
	authorization ApplicationAuthorization, signal context.Context, icon string) error {
	observation := authorization.identity()
	identity := authorization
	_, err := withOperation(a, owner, client, identity.CuaApplicationGrant, signal, func(signal context.Context) (struct{}, error) {
		return struct{}{}, a.selectInOrder(owner, observation, func() error {
			return a.selectNow(owner, client, handle, &identity, observation, signal, icon)
		})
	})
	return err
}

func (a *ApplicationAccess) selectNow(owner agent.Agent, client *NativeClient, handle CuaAppHandle,
	identity *ApplicationAuthorization, observation ApplicationIdentity, signal context.Context, icon string) error {
	if err := throwIfAborted(signal); err != nil {
		return err
	}
	var existing *selection
	if !client.Disposed() {
		a.mu.Lock()
		if state := a.clients[client]; state != nil {
			existing = state.handles[handle]
		}
		a.mu.Unlock()
	}
	if existing != nil {
		identity.ID = existing.identity.ID
		permitted, err := withState(a.store, signal, func(tx *PermissionTransaction) (bool, error) {
			app, ok := tx.State.Applications.Get(string(identity.ID))
			if !a.permitted(existing, app, ok) {
				return false, nil
			}
			return true, a.save(tx, identity.ID, app, observation)
		})
		if err != nil {
			return err
		}
		if permitted {
			return nil
		}
		a.invalidate(identity.ID, owner)
		return NewNativeError("APP_ACCESS_REVOKED", "Application access changed; acquire a fresh application handle after consent", nil)
	}
	sessionID := string(owner.ID())
	observed, err := withState(a.store, signal, func(tx *PermissionTransaction) (ApplicationPermission, error) {
		matches := matchingApplications(tx.State.Applications, observation)
		find := func(test func(ApplicationPermission) bool) *matched[ApplicationPermission] {
			for i := range matches {
				if test(matches[i].App) {
					return &matches[i]
				}
			}
			return nil
		}
		decisionIs := func(kind string) func(ApplicationPermission) bool {
			return func(app ApplicationPermission) bool {
				d, ok := app.Sessions.Get(sessionID)
				return ok && d.Decision == kind
			}
		}
		resolved := find(func(app ApplicationPermission) bool { return identity.Persistable && app.Always != nil })
		if resolved == nil {
			resolved = find(decisionIs("deny"))
		}
		if resolved == nil {
			resolved = find(decisionIs("allow"))
		}
		if resolved == nil && len(matches) > 0 {
			resolved = &matches[0]
		}
		if resolved == nil {
			return emptyPermission(), nil
		}
		identity.ID = resolved.ID
		return resolved.App, nil
	})
	if err != nil {
		return err
	}
	saved := identity.Persistable && observed.Always != nil
	decision, hasDecision := observed.Sessions.Get(sessionID)
	scope := "session"
	if saved {
		scope = "persistent"
	}
	if !saved && hasDecision && decision.Decision == "deny" {
		return a.denied(identity.CuaApplicationGrant)
	}
	if client.Disposed() {
		return NewNativeError("NATIVE_CLOSED", "Helper is closed; acquire fresh application handles", nil)
	}
	if !saved && !(hasDecision && decision.Decision == "allow") {
		questions, ok := cordis.Get(a.ctx, userquestions.Key)
		if !ok || questions == nil {
			return NewNativeError("APP_APPROVAL_UNAVAILABLE", "No human answerer is available for application access", nil)
		}
		options := []userquestions.AskUserQuestionOption{{Label: "Allow for this session"}, {Label: "Deny"}}
		persistable := identity.Persistable && a.store.Persistent()
		if persistable {
			options = append(options, userquestions.AskUserQuestionOption{Label: "Always allow"})
		}
		display := sessionApplicationAccessDisplay
		if persistable {
			display = applicationAccessDisplay
		}
		detail := display.Detail["en"]
		intent := &userquestions.AskUserQuestionIntent{Kind: userquestions.IntentApproval, Approve: "Allow for this session", Reject: "Deny",
			Subject: &userquestions.IntentSubject{Name: identity.Name, Icon: icon},
			Display: &userquestions.IntentDisplay{Question: display.Question, Detail: display.Detail, Approve: display.Approve}}
		if persistable {
			always := "Always allow"
			intent.Always = &always
		}
		result, err := questions.Ask(userquestions.AskUserQuestionRequest{Agent: owner, Signal: signal, Questions: []userquestions.AskUserQuestionItem{{
			ID:       "cua-app-access",
			Question: "Allow computer use to launch if needed, read, capture, and control " + identity.Name + "?",
			Detail:   &detail, Options: options, Intent: intent,
		}}})
		if err != nil {
			switch userQuestionCode(err) {
			case "ASK_CANCELLED":
				a.invalidate(identity.ID, owner)
				if !a.lifetime.aborted() {
					if err := a.decide(owner.ID(), *identity, "deny"); err != nil {
						return err
					}
				}
				return a.denied(identity.CuaApplicationGrant)
			case userquestions.CodeDelegatedCaller:
				return NewNativeError("APP_APPROVAL_UNAVAILABLE", "Application approval is unavailable in delegated tasks; ask the main task to perform this operation", nil)
			}
			return err
		}
		if err := throwIfAborted(signal); err != nil {
			return err
		}
		chosen := ""
		for _, answer := range result.Answers {
			if answer.ID != "cua-app-access" {
				continue
			}
			if (answer.Custom == nil || strings.TrimSpace(*answer.Custom) == "") && len(answer.Selected) == 1 {
				chosen = answer.Selected[0]
			}
			break
		}
		switch {
		case chosen == "Allow for this session":
			scope = "session"
		case chosen == "Always allow" && identity.Persistable && a.store.Persistent():
			scope = "persistent"
		default:
			if err := a.decide(owner.ID(), *identity, "deny"); err != nil {
				return err
			}
			a.invalidate(identity.ID, owner)
			return a.denied(identity.CuaApplicationGrant)
		}
	}
	if client.Disposed() {
		return NewNativeError("NATIVE_CLOSED", "Helper is closed; acquire fresh application handles", nil)
	}
	grant := identity.CuaApplicationGrant
	authorized, err := withState(a.store, signal, func(tx *PermissionTransaction) (authorizedRecord, error) {
		if err := throwIfAborted(signal); err != nil {
			return authorizedRecord{}, err
		}
		app, ok := tx.State.Applications.Get(string(identity.ID))
		if !ok {
			app = emptyPermission()
		}
		previous, hasPrevious := app.Sessions.Get(sessionID)
		observedPrevious, hasObserved := observed.Sessions.Get(sessionID)
		if app.Revoked != observed.Revoked || hasPrevious != hasObserved || (hasPrevious && previous.Revision != observedPrevious.Revision) {
			return authorizedRecord{}, NewNativeError("APP_ACCESS_REVOKED", "Application consent changed while awaiting approval; select the application again", nil)
		}
		if scope == "persistent" && !saved && !a.store.Persistent() {
			return authorizedRecord{}, a.denied(grant)
		}
		if hasPrevious && previous.Decision == "allow" && (scope == "session" || app.Always != nil) {
			return authorizedRecord{app.Revoked, previous.Revision}, a.save(tx, identity.ID, app, observation)
		}
		revision := previous.Revision + 1
		next := app.clone()
		if scope == "persistent" {
			always := grant
			next.Always = &always
		}
		next.Sessions.Set(sessionID, sessionDecision{Identity: grant, Decision: "allow", Revision: revision})
		return authorizedRecord{next.Revoked, revision}, a.save(tx, identity.ID, next, observation)
	})
	if err != nil {
		return err
	}
	if err := throwIfAborted(signal); err != nil {
		return err
	}
	if client.Disposed() {
		return NewNativeError("NATIVE_CLOSED", "Helper is closed; acquire fresh application handles", nil)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	state := a.clients[client]
	if state == nil {
		state = &clientSelections{agent: owner, handles: map[CuaAppHandle]*selection{}}
	}
	for previous, previousState := range a.clients {
		if previousState.agent == owner && previous != client {
			for _, selected := range previousState.handles {
				selected.lifetime.abort(nil)
			}
			delete(a.clients, previous)
		}
	}
	state.handles[handle] = &selection{identity: grant, scope: scope, sessionID: owner.ID(), revoked: authorized.revoked,
		revision: authorized.revision, lifetime: newController()}
	a.clients[client] = state
	return nil
}

// Run enforces live consent at the operation that dispatches native work.
// prepare is an optional interactive preparation outside the application
// lock; dispatch rechecks access after it settles. No implicit retry
// follows consent or cancellation.
func Run[T any](a *ApplicationAccess, client *NativeClient, handle CuaAppHandle, signal context.Context,
	dispatch func(signal context.Context) (T, error), prepare func(signal context.Context) error) (T, error) {
	var zero T
	owner, selected, lifetime, stop, requireAccess, err := a.authorizedHandle(client, handle, signal)
	if err != nil {
		return zero, err
	}
	defer stop()
	if prepare != nil {
		if err := requireAccess(); err != nil {
			return zero, err
		}
		if err := prepare(lifetime); err != nil {
			return zero, err
		}
		if err := throwIfAborted(lifetime); err != nil {
			return zero, err
		}
	}
	return withApplication(a.store, selected.identity.ID, lifetime, func() (T, error) {
		if err := requireAccess(); err != nil {
			return zero, err
		}
		return withOperation(a, owner, client, selected.identity, lifetime, dispatch)
	})
}

// ReadCached reads helper-owned metadata without queuing behind desktop
// input. Consent is checked again before delivery.
func ReadCached[T any](a *ApplicationAccess, client *NativeClient, handle CuaAppHandle, signal context.Context,
	read func(signal context.Context) (T, error)) (T, error) {
	var zero T
	owner, selected, lifetime, stop, requireAccess, err := a.authorizedHandle(client, handle, signal)
	if err != nil {
		return zero, err
	}
	defer stop()
	return withOperation(a, owner, client, selected.identity, lifetime, func(authorized context.Context) (T, error) {
		if err := requireAccess(); err != nil {
			return zero, err
		}
		result, err := read(authorized)
		if err != nil {
			return zero, err
		}
		if err := requireAccess(); err != nil {
			return zero, err
		}
		return result, nil
	})
}

func (a *ApplicationAccess) authorizedHandle(client *NativeClient, handle CuaAppHandle, signal context.Context) (
	agent.Agent, *selection, context.Context, func(), func() error, error) {
	a.mu.Lock()
	state := a.clients[client]
	var selected *selection
	if state != nil {
		selected = state.handles[handle]
	}
	a.mu.Unlock()
	if state == nil || selected == nil {
		return nil, nil, nil, nil, nil, NewNativeError("APP_ACCESS_REQUIRED", "Select the application with getApp and obtain user consent before reading or controlling it", nil)
	}
	if selected.lifetime.aborted() {
		return nil, nil, nil, nil, nil, NewNativeError("APP_ACCESS_REVOKED", "Application access was revoked; stop using this application", nil)
	}
	lifetime, stop := anySignal(signal, a.lifetime.ctx, selected.lifetime.ctx)
	requireAccess := func() error {
		permitted, err := withState(a.store, lifetime, func(tx *PermissionTransaction) (bool, error) {
			app, ok := tx.State.Applications.Get(string(selected.identity.ID))
			return a.permitted(selected, app, ok), nil
		})
		if err != nil {
			return err
		}
		if !permitted {
			a.invalidate(selected.identity.ID, state.agent)
			return NewNativeError("APP_ACCESS_REVOKED", "Application access was revoked; stop using this application", nil)
		}
		if client.Disposed() {
			return NewNativeError("NATIVE_CLOSED", "Helper is closed; acquire fresh application handles", nil)
		}
		return nil
	}
	return state.agent, selected, lifetime, stop, requireAccess, nil
}

func (a *ApplicationAccess) selectInOrder(owner agent.Agent, identity ApplicationIdentity, run func() error) error {
	a.mu.Lock()
	selections := a.selections[owner.ID()]
	if selections == nil {
		selections = newOrderedMap[*pendingSelection]()
		a.selections[owner.ID()] = selections
	}
	matches := matchingApplications(selections, identity)
	id := identity.ID
	if len(matches) > 0 {
		id = matches[0].ID
	}
	parts := []ApplicationIdentity{identity}
	for _, match := range matches {
		parts = append(parts, ApplicationIdentity{ID: match.ID, Attributes: match.App.attributes})
	}
	pending := &pendingSelection{attributes: applicationAttributesOf(parts...), done: make(chan struct{})}
	selections.Set(string(id), pending)
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if current, _ := selections.Get(string(id)); current == pending {
			selections.Delete(string(id))
		}
		if selections.Len() == 0 && a.selections[owner.ID()] == selections {
			delete(a.selections, owner.ID())
		}
		a.mu.Unlock()
		close(pending.done)
	}()
	for _, match := range matches {
		<-match.App.done
	}
	return run()
}

func withOperation[T any](a *ApplicationAccess, owner agent.Agent, client *NativeClient, identity CuaApplicationGrant,
	signal context.Context, dispatch func(signal context.Context) (T, error)) (T, error) {
	var zero T
	operation := &accessOperation{agent: owner, client: client, identity: identity, controller: newController(), done: make(chan struct{})}
	a.mu.Lock()
	a.active[operation] = true
	a.mu.Unlock()
	lifetime, stop := anySignal(signal, a.lifetime.ctx, operation.controller.ctx)
	defer func() {
		stop()
		a.mu.Lock()
		delete(a.active, operation)
		a.mu.Unlock()
		close(operation.done)
	}()
	fail := func(err error) (T, error) {
		if operation.controller.aborted() {
			return zero, abortReason(operation.controller.ctx)
		}
		return zero, err
	}
	if err := throwIfAborted(lifetime); err != nil {
		return fail(err)
	}
	result, err := dispatch(lifetime)
	if err != nil {
		return fail(err)
	}
	if err := throwIfAborted(lifetime); err != nil {
		return fail(err)
	}
	return result, nil
}

// Forget releases the disposed agent's handles while retaining its
// session decisions.
func (a *ApplicationAccess) Forget(owner agent.Agent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for client, state := range a.clients {
		if state.agent == owner {
			delete(a.clients, client)
		}
	}
}

func (a *ApplicationAccess) permitted(selected *selection, app ApplicationPermission, ok bool) bool {
	if !ok {
		return false
	}
	if selected.lifetime.aborted() || app.Revoked != selected.revoked {
		return false
	}
	if selected.scope == "persistent" {
		return app.Always != nil
	}
	session, has := app.Sessions.Get(string(selected.sessionID))
	return has && session.Decision == "allow" && session.Revision == selected.revision
}

func (a *ApplicationAccess) denied(identity CuaApplicationGrant) *NativeError {
	return NewNativeError("APP_ACCESS_DENIED", "The user denied access to "+identity.Name+". Do not retry or use another tool to bypass this decision.", nil)
}

func (a *ApplicationAccess) decide(sessionID session.SessionID, identity ApplicationAuthorization, decision string) error {
	_, err := withState(a.store, a.lifetime.ctx, func(tx *PermissionTransaction) (struct{}, error) {
		app, ok := tx.State.Applications.Get(string(identity.ID))
		if !ok {
			app = emptyPermission()
		}
		next := app.clone()
		previous, _ := next.Sessions.Get(string(sessionID))
		next.Sessions.Set(string(sessionID), sessionDecision{
			Identity: CuaApplicationGrant{ID: identity.ID, Name: identity.Name, ExecutablePath: identity.ExecutablePath},
			Decision: decision, Revision: previous.Revision + 1,
		})
		return struct{}{}, a.save(tx, identity.ID, next, identity.identity())
	})
	return err
}

func (a *ApplicationAccess) invalidate(id CuaApplicationId, owner agent.Agent) []*NativeClient {
	a.mu.Lock()
	clients := map[*NativeClient]bool{}
	var order []*NativeClient
	add := func(client *NativeClient) {
		if !clients[client] {
			clients[client] = true
			order = append(order, client)
		}
	}
	for client, state := range a.clients {
		for _, selected := range state.handles {
			if selected.identity.ID == id && (owner == nil || state.agent.ID() == owner.ID()) {
				selected.lifetime.abort(NewNativeError("APP_ACCESS_REVOKED", "Application access was revoked; stop using this application", nil))
				add(client)
			}
		}
	}
	for operation := range a.active {
		if operation.identity.ID == id && (owner == nil || operation.agent.ID() == owner.ID()) {
			operation.controller.abort(a.denied(operation.identity))
			add(operation.client)
		}
	}
	a.mu.Unlock()
	for _, client := range order {
		client.Invalidate()
	}
	return order
}

func emptyPermission() ApplicationPermission {
	return ApplicationPermission{Revoked: 0, Sessions: newOrderedMap[sessionDecision]()}
}

func (a *ApplicationAccess) withApplications(ids []CuaApplicationId, operation func() (bool, error)) (bool, error) {
	if len(ids) == 0 {
		return operation()
	}
	return withApplication(a.store, ids[0], a.lifetime.ctx, func() (bool, error) {
		return a.withApplications(ids[1:], operation)
	})
}

func (a *ApplicationAccess) save(tx *PermissionTransaction, id CuaApplicationId, app ApplicationPermission, observation ApplicationIdentity) error {
	applications := tx.State.Applications.Clone()
	applications.Set(string(id), app)
	matches := matchingApplications(applications, ApplicationIdentity{ID: id, Attributes: observation.Attributes})
	parts := []ApplicationIdentity{observation}
	for _, match := range matches {
		parts = append(parts, ApplicationIdentity{ID: match.ID, Attributes: match.App.Attributes})
	}
	attributes := applicationAttributesOf(parts...)
	for _, match := range matches {
		permission := match.App
		permission.Attributes = attributes
		applications.Set(string(match.ID), permission)
	}
	if deepEqualJSON(tx.State.Applications, applications) {
		return nil
	}
	state := tx.State
	state.Applications = applications
	return tx.Save(state)
}

// deepEqualJSON is `isDeepStrictEqual` over JSON-shaped records (key order
// ignored).
func deepEqualJSON(a, b any) bool {
	left, err1 := json.Marshal(a)
	right, err2 := json.Marshal(b)
	if err1 != nil || err2 != nil {
		return false
	}
	var l, r any
	_ = json.Unmarshal(left, &l)
	_ = json.Unmarshal(right, &r)
	return reflect.DeepEqual(l, r)
}
