// The change request states' Host sources of DSH
// packages/experimental/client-ui-forge/src/index.ts (same file, split for
// readability): the Session corpus, binding projection changes, and the stored
// states behind the `changeRequestStates` stream.

package clientuiforge

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
	forgesession "github.com/zeokeel/zeokeel/packages/experimental/forge-session"
	"github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	sessionprojectioncache "github.com/zeokeel/zeokeel/packages/session/session-projection-cache"
	storagedomain "github.com/zeokeel/zeokeel/packages/storage/storage-domain"
)

// changeRequestStatesDomain is DSH `changeRequestStatesDomain`.
var changeRequestStatesDomain = storagedomain.DomainSpec{
	Name: "forge_panel_change_requests", Version: 1, Layout: "per-record",
	InvalidRecords: storagedomain.InvalidRecordsBackupAndSkip,
	Tables: []storagedomain.TableSpec{{
		Name:        "states",
		ValueSchema: storagedomain.JSONSchema[ForgeChangeRequestListState](validateListState),
	}},
}

func validateListState(state ForgeChangeRequestListState) error {
	if state.URL == "" || state.Number <= 0 {
		return errors.New("a change request state needs a URL and a positive number")
	}
	return nil
}

// hostStateSources reads the Session corpus, follows binding changes, and opens
// the stored states.
type hostStateSources struct {
	ctx       cordis.Context
	query     *sessionquery.SessionQueryEngine
	cache     *sessionprojectioncache.SessionProjectionCache
	facility  *storagedomain.DomainFacility
	store     *session.SessionStore
	projected *sessionprojection.SessionProjectionRegistry
	forge     *forge.ForgeService
	sessions  *forgesession.ForgeSessionService
}

func (c *ForgePanelController) stateSources() (ChangeRequestStateSources, error) {
	query, ok := cordis.Get(c.ctx, sessionquery.Key)
	if !ok {
		return nil, errors.New("forge-panel: change request states need the sessionQuery, sessionProjectionCache, storageDomain, and sessions services")
	}
	cache, cacheOK := cordis.Get(c.ctx, sessionprojectioncache.Key)
	facility, facilityOK := cordis.Get(c.ctx, storagedomain.Key)
	store, storeOK := cordis.Get(c.ctx, session.Key)
	projected, projectedOK := cordis.Get(c.ctx, sessionprojection.Key)
	forgeService, forgeOK := cordis.Get(c.ctx, forge.Key)
	forgeSessions, sessionsOK := cordis.Get(c.ctx, forgesession.Key)
	if !cacheOK || !facilityOK || !storeOK || !projectedOK || !forgeOK || !sessionsOK {
		return nil, errors.New("forge-panel: change request states need the sessionQuery, sessionProjectionCache, storageDomain, and sessions services")
	}
	return &hostStateSources{
		ctx: c.ctx, query: query, cache: cache, facility: facility, store: store,
		projected: projected, forge: forgeService, sessions: forgeSessions,
	}, nil
}

// visibleURLs is the visible binding URLs of a live Session.
func (h *hostStateSources) visibleURLs(target *session.Session) []string {
	urls := []string{}
	for _, entry := range h.sessions.ChangeRequests(target) {
		urls = append(urls, entry.URL)
	}
	return urls
}

// Sessions lists every Session with its visible bindings.
func (h *hostStateSources) Sessions(signal context.Context) ([]ListedSession, error) {
	records, err := h.query.ListSessions(signal)
	if err != nil {
		return nil, err
	}
	listed := make([]ListedSession, 0, len(records))
	for _, record := range records {
		if live, ok := h.store.Get(record.Header.ID); ok {
			urls := h.visibleURLs(live)
			listed = append(listed, ListedSession{ID: record.Header.ID, URLs: &urls})
			continue
		}
		urls, known := h.cachedURLs(record.Header)
		if !known {
			listed = append(listed, ListedSession{ID: record.Header.ID})
			continue
		}
		listed = append(listed, ListedSession{ID: record.Header.ID, URLs: &urls})
	}
	return listed, nil
}

// cachedURLs reads the visible binding URLs of a Session from the projection
// cache; known is false when the cache holds no summary.
func (h *hostStateSources) cachedURLs(header session.SessionHeader) ([]string, bool) {
	snapshot, ok, err := h.cache.CachedSnapshot(header, sessionprojection.KeySelection("forgeChangeRequests"))
	if err != nil || !ok {
		return nil, false
	}
	raw, held := snapshot.Values["forgeChangeRequests"]
	if !held {
		return nil, false
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, false
	}
	var state struct {
		Bindings []struct {
			URL       string `json:"url"`
			Dismissed bool   `json:"dismissed"`
		} `json:"bindings"`
	}
	if err := json.Unmarshal(encoded, &state); err != nil {
		return nil, false
	}
	urls := []string{}
	for _, binding := range state.Bindings {
		if !binding.Dismissed {
			urls = append(urls, binding.URL)
		}
	}
	return urls, true
}

// OnBindings follows the visible bindings of loaded Sessions.
func (h *hostStateSources) OnBindings(listener func(id session.SessionID, urls []string)) (func(), error) {
	stop, err := h.projected.OnChanged(h.ctx, func(target *session.Session, key sessionprojection.ProjectionKey, _ any, _ session.SessionSeq) {
		if key == "forgeChangeRequests" {
			listener(target.ID(), h.visibleURLs(target))
		}
	})
	if err != nil {
		return nil, err
	}
	return func() {
		if stop != nil {
			stop()
		}
	}, nil
}

// RefOf is the change request a URL names.
func (h *hostStateSources) RefOf(url string) (forge.ChangeRequestRef, bool) {
	return h.forge.ChangeRequestFromURL(url)
}

// Watch polls the brief of a change request.
func (h *hostStateSources) Watch(ref forge.ChangeRequestRef, listener forge.ChangeRequestBriefListener, known *forge.ChangeRequestKnownState) (func(), error) {
	stop, err := h.forge.WatchBrief(h.ctx, ref, listener, known)
	if err != nil {
		return nil, err
	}
	return func() {
		if stop != nil {
			stop.Dispose()
		}
	}, nil
}

// Open opens the stored states.
func (h *hostStateSources) Open() (OpenedStates, error) {
	domain, err := h.facility.Open(changeRequestStatesDomain)
	if err != nil {
		return nil, err
	}
	table, err := domain.Table("states")
	if err != nil {
		_ = domain.Close()
		return nil, err
	}
	return &hostOpenedStates{typed: storagedomain.TypedTable[ForgeChangeRequestListState](table), domain: domain}, nil
}

// Report reports a failed durable write.
func (h *hostStateSources) Report(err error) {
	h.ctx.Logger().Warn("forge-panel: storing a change request state failed: "+messageOf(err), nil)
}

// hostOpenedStates is one run's storage handle.
type hostOpenedStates struct {
	typed  storagedomain.Typed[ForgeChangeRequestListState]
	domain *storagedomain.Domain
}

func (o *hostOpenedStates) Table() StoredStates { return &hostStoredStates{typed: o.typed} }

func (o *hostOpenedStates) Close() error { return o.domain.Close() }

// hostStoredStates is the run's table.
type hostStoredStates struct {
	typed storagedomain.Typed[ForgeChangeRequestListState]
}

func (s *hostStoredStates) Get(key string) (ForgeChangeRequestListState, bool) {
	state, ok, _ := s.typed.Get(key)
	return state, ok
}

func (s *hostStoredStates) Entries() map[string]ForgeChangeRequestListState {
	entries, err := s.typed.Entries()
	if err != nil {
		return map[string]ForgeChangeRequestListState{}
	}
	states := make(map[string]ForgeChangeRequestListState, len(entries))
	for _, entry := range entries {
		if state, ok := entry.Value.(ForgeChangeRequestListState); ok {
			states[entry.Key] = state
		}
	}
	return states
}

func (s *hostStoredStates) Put(key string, value ForgeChangeRequestListState) error {
	return s.typed.Put(key, value)
}

func (s *hostStoredStates) Delete(key string) (bool, error) {
	return s.typed.Delete(key)
}

// nowMillis is Date.now().
func nowMillis() int64 { return time.Now().UnixMilli() }

// jsonMarshal encodes a value the way the keys above are compared.
func jsonMarshal(value any) ([]byte, error) { return json.Marshal(value) }
