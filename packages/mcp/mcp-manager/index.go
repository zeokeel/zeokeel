// Port of DSH packages/mcp/mcp-manager/src/index.ts: the MCP server manager
// (`ctx.mcpManager`), one fleet of mcp-client instances built from configured
// entries and plugin-contributed registrations.
//
// Connection handling stays entirely in mcp-client, which the manager reaches
// only through its McpClientHost. The manager owns entry validation of its own
// fields, instance lifecycle, the aggregated status registry, and the
// restart / probe / watch operations a management surface calls through Remote.

package mcpmanager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	credentials "github.com/zeokeel/zeokeel/packages/credentials/credentials"
	mcpclient "github.com/zeokeel/zeokeel/packages/mcp/mcp-client"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.mcpManager`).
const ServiceName = "mcpManager"

// Key is the typed handle of the `mcpManager` service.
var Key = cordis.NewServiceKey[*McpServerManager](ServiceName)

// Config is the manager's schema: live server entries keyed by serverName.
var Config = schemastery.Object(
	schemastery.Field("servers", schemastery.Dict(ServerEntrySchema).Default(map[string]any{}).Volatile()),
)

// Options is the decoded Config.
type Options struct {
	// Servers is the live `servers` dictionary reference.
	Servers *cosmokit.Volatile `json:"servers"`
}

// probeCancellation identifies one in-flight probe so replacement can cancel
// it.
type probeCancellation struct{ cancel context.CancelFunc }

// managedRecord is one server's child instance, probes, and any cleanup
// failure retained by the manager.
type managedRecord struct {
	oauth         *mcpclient.McpOAuthAuthorization
	signingOut    bool
	entrySnapshot McpManagedServerEntry
	instance      *mcpclient.McpServerInstance
	probes        map[*probeCancellation]bool
	failure       *mcpclient.McpCloseResult
	retired       bool
	detachStatus  func()
	cell          mcpclient.McpConnectionStatusHandle
}

// McpServerManager is the manager service. Reconciliation and Restart
// serialize instance replacement; probes run independently.
type McpServerManager struct {
	ctx  cordis.Context
	host *mcpclient.McpClientHost
	// serversRef is the live `servers` dictionary.
	serversRef *cosmokit.Volatile

	// opMu serializes lifecycle operations.
	opMu sync.Mutex

	mu            sync.Mutex
	instances     map[string]*managedRecord
	statuses      map[string]McpManagedServerStatus
	registrations map[string]McpManagedServerEntry
	watchers      map[*func()]bool
	lifetime      context.Context
	stopLifetime  context.CancelFunc
	stopped       bool
	signingOut    map[string]bool

	// status is the `mcp-manager/status` subscriber gateway (status_gateway.go).
	status statusGateway
	// statusEmits tracks in-flight background dispatches so teardown can drain
	// them (DSH's `void ctx.parallel(...)` never joins; Go cannot leak them).
	statusEmits sync.WaitGroup
}

// NewMcpServerManager validates the configuration and builds the manager.
func NewMcpServerManager(ctx cordis.Context, options Options) (*McpServerManager, error) {
	lifetime, stop := context.WithCancel(context.Background())
	manager := &McpServerManager{
		ctx: ctx, host: mcpclient.NewMcpClientHost(ctx), serversRef: options.Servers,
		instances: map[string]*managedRecord{}, statuses: map[string]McpManagedServerStatus{},
		registrations: map[string]McpManagedServerEntry{}, watchers: map[*func()]bool{},
		lifetime: lifetime, stopLifetime: stop,
	}
	if err := manager.validateEntries(manager.entries()); err != nil {
		return nil, err
	}
	return manager, nil
}

// Name implements the Cordis service.
func (*McpServerManager) Name() string { return ServiceName }

// configuredEntries decodes the live `servers` dictionary.
func (m *McpServerManager) configuredEntries() (map[string]McpManagedServerEntry, error) {
	if m.serversRef == nil {
		return map[string]McpManagedServerEntry{}, nil
	}
	snapshot := m.serversRef.Get()
	if snapshot == nil {
		return map[string]McpManagedServerEntry{}, nil
	}
	raw, ok := snapshot.(map[string]any)
	if !ok {
		encoded, err := json.Marshal(snapshot)
		if err != nil {
			return map[string]McpManagedServerEntry{}, err
		}
		if err := json.Unmarshal(encoded, &raw); err != nil {
			return map[string]McpManagedServerEntry{}, err
		}
	}
	return parseServerDictionary(raw)
}

// parseServerDictionary decodes one `servers` dictionary value; every entry is
// validated with the same schema as activation (`ServerEntrySchema`), and the
// first defect names its path.
func parseServerDictionary(raw map[string]any) (map[string]McpManagedServerEntry, error) {
	out := make(map[string]McpManagedServerEntry, len(raw))
	names := make([]string, 0, len(raw))
	for name := range raw {
		names = append(names, name)
	}
	sortStrings(names)
	for _, name := range names {
		entry, err := ParseServerEntry(raw[name])
		if err != nil {
			return out, fmt.Errorf("servers.%s: %w", name, err)
		}
		out[name] = entry
	}
	return out, nil
}

// CheckConfigCandidate is DSH's `internal/config` listener for the manager's
// own entry: a candidate `servers` dictionary may not take a name a plugin
// already registers, and the dictionary merged over the registered entries must
// still validate. The loader runs it on the pre-write candidate and on every
// volatile update, so the rejected write never reaches the profile.
func (m *McpServerManager) CheckConfigCandidate(candidate cordis.Value) error {
	var options Options
	if err := schemastery.Decode(candidate, &options); err != nil {
		return err
	}
	configured := map[string]McpManagedServerEntry{}
	if options.Servers != nil {
		snapshot := options.Servers.Get()
		if snapshot != nil {
			raw, ok := snapshot.(map[string]any)
			if !ok {
				encoded, err := json.Marshal(snapshot)
				if err != nil {
					return err
				}
				if err := json.Unmarshal(encoded, &raw); err != nil {
					return err
				}
			}
			entries, err := parseServerDictionary(raw)
			if err != nil {
				return err
			}
			configured = entries
		}
	}
	m.mu.Lock()
	registered := make(map[string]McpManagedServerEntry, len(m.registrations))
	for name, entry := range m.registrations {
		registered[name] = entry
	}
	m.mu.Unlock()
	names := make([]string, 0, len(registered))
	for name := range registered {
		names = append(names, name)
	}
	sortStrings(names)
	for _, name := range names {
		if _, taken := configured[name]; taken {
			return fmt.Errorf("servers.%s: a plugin already registers this server name — rename the entry key", name)
		}
	}
	// DSH validates `{ ...servers, ...registrations }`: a registered entry wins.
	merged := make(map[string]McpManagedServerEntry, len(configured)+len(registered))
	for name, entry := range configured {
		merged[name] = entry
	}
	for name, entry := range registered {
		merged[name] = entry
	}
	return m.validateEntries(merged)
}

// entries returns configured entries followed by registered entries.
func (m *McpServerManager) entries() map[string]McpManagedServerEntry {
	configured, err := m.configuredEntries()
	if err != nil {
		configured = map[string]McpManagedServerEntry{}
	}
	merged := map[string]McpManagedServerEntry{}
	for name, entry := range configured {
		merged[name] = entry
	}
	m.mu.Lock()
	for name, entry := range m.registrations {
		if _, taken := merged[name]; !taken {
			merged[name] = entry
		}
	}
	m.mu.Unlock()
	return merged
}

// entryOrder returns the entry names: configured in document order, then
// registered.
func (m *McpServerManager) entryOrder() []string {
	order := []string{}
	configured, err := m.configuredEntries()
	if err != nil {
		configured = map[string]McpManagedServerEntry{}
	}
	names := make([]string, 0, len(configured))
	for name := range configured {
		names = append(names, name)
	}
	sortStrings(names)
	order = append(order, names...)
	m.mu.Lock()
	registered := make([]string, 0, len(m.registrations))
	for name := range m.registrations {
		if _, taken := configured[name]; !taken {
			registered = append(registered, name)
		}
	}
	m.mu.Unlock()
	sortStrings(registered)
	return append(order, registered...)
}

// List reads configured and registered servers and retained runtime records
// without mounting or probing.
func (m *McpServerManager) List() []McpManagedServerView {
	entries := m.entries()
	names := m.entryOrder()
	m.mu.Lock()
	seen := map[string]bool{}
	for _, name := range names {
		seen[name] = true
	}
	retained := make([]string, 0, len(m.instances))
	for name := range m.instances {
		if !seen[name] {
			retained = append(retained, name)
		}
	}
	m.mu.Unlock()
	sortStrings(retained)
	names = append(names, retained...)
	views := make([]McpManagedServerView, 0, len(names))
	for _, name := range names {
		m.mu.Lock()
		record := m.instances[name]
		m.mu.Unlock()
		var authorization *mcpclient.McpOAuthAttemptView
		if record != nil && record.oauth != nil {
			authorization = record.oauth.Current()
		}
		_, configured := entries[name]
		views = append(views, McpManagedServerView{
			Name: name, Configured: configured, Status: m.currentStatus(name, entries), Authorization: authorization,
		})
	}
	return views
}

// Register contributes one server for the calling plugin's lifetime; the
// returned disposer removes it.
func (m *McpServerManager) Register(owner cordis.Context, name string, entry map[string]any) (func(), error) {
	resolved, err := ParseServerEntry(withEnabled(entry, true))
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return nil, errors.New("mcp-manager: the manager is disposed")
	}
	_, registered := m.registrations[name]
	m.mu.Unlock()
	_, configured := m.entries()[name]
	if configured || registered {
		return nil, fmt.Errorf("mcp-manager: server %q is already configured or registered", name)
	}
	merged := m.entries()
	merged[name] = resolved
	if err := m.validateEntries(merged); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.registrations[name] = resolved
	m.mu.Unlock()
	m.entriesChanged("registration of " + fmt.Sprintf("%q", name))
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			delete(m.registrations, name)
			stopped := m.stopped
			m.mu.Unlock()
			if !stopped {
				m.entriesChanged("removal of " + fmt.Sprintf("%q", name))
			}
		})
	}, nil
}

func withEnabled(entry map[string]any, enabled bool) map[string]any {
	copied := make(map[string]any, len(entry)+1)
	for key, value := range entry {
		copied[key] = value
	}
	copied["enabled"] = enabled
	return copied
}

// Watch streams server views: the current list on subscription, then the
// complete list again after each status or entry change.
func (m *McpServerManager) Watch(signal context.Context) (<-chan []McpManagedServerView, error) {
	ended, cancel := combineContexts(m.lifetime, signal)
	wake := make(chan struct{}, 1)
	notify := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	notifyHandle := &notify
	m.mu.Lock()
	m.watchers[notifyHandle] = true
	m.mu.Unlock()
	out := make(chan []McpManagedServerView, 1)
	go func() {
		defer close(out)
		defer func() {
			m.mu.Lock()
			delete(m.watchers, notifyHandle)
			m.mu.Unlock()
			cancel()
		}()
		dirty := true
		for {
			if !dirty {
				select {
				case <-wake:
				case <-ended.Done():
					return
				}
			}
			if ended.Err() != nil {
				return
			}
			dirty = false
			select {
			case out <- m.List():
			case <-ended.Done():
				return
			}
		}
	}()
	return out, nil
}

// WhenSettled waits until no listed server is in the first attempt of a
// connection.
func (m *McpServerManager) WhenSettled(signal context.Context) ([]string, error) {
	firstAttempts := func(views []McpManagedServerView) []string {
		pending := []string{}
		for _, view := range views {
			if view.Status.State == "connecting" && view.Status.Attempt == 0 {
				pending = append(pending, view.Name)
			}
		}
		return pending
	}
	pending := firstAttempts(m.List())
	stream, err := m.Watch(signal)
	if err != nil {
		return pending, err
	}
	for views := range stream {
		pending = firstAttempts(views)
		if len(pending) == 0 {
			return pending, nil
		}
	}
	return pending, nil
}

// Restart rebuilds one server from its current entry.
func (m *McpServerManager) Restart(name string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if _, ok := m.entries()[name]; !ok {
		return fmt.Errorf("mcp-manager: unknown server %q — it is neither configured nor registered", name)
	}
	return m.remount(name)
}

// Probe probes one configured server without touching its live instance.
func (m *McpServerManager) Probe(name string, options mcpclient.McpProbeOptions) (mcpclient.McpProbeResult, error) {
	record, entry, err := m.recordFor(name)
	if err != nil {
		return mcpclient.McpProbeResult{}, err
	}
	lifetime, cancel := context.WithCancel(context.Background())
	signal := lifetime
	if options.Signal != nil {
		combined, combinedCancel := combineContexts(lifetime, options.Signal)
		signal = combined
		defer combinedCancel()
	}
	options.Signal = signal
	handle := &probeCancellation{cancel: cancel}
	m.mu.Lock()
	record.probes[handle] = true
	m.mu.Unlock()
	config, err := m.clientConfig(name, entry)
	if err != nil {
		m.mu.Lock()
		delete(record.probes, handle)
		m.mu.Unlock()
		cancel()
		return mcpclient.McpProbeResult{}, err
	}
	result, probeErr := m.host.Probe(config, options)
	m.mu.Lock()
	delete(record.probes, handle)
	m.mu.Unlock()
	cancel()
	if !result.Close.CloseConfirmed || result.Close.CleanupError != "" {
		closure := result.Close
		m.retainCleanupFailure(record, closure)
		m.setStatus(name, McpManagedServerStatus{State: "failed", Reason: ReasonCleanup, Result: m.retainedFailure(record)})
	}
	return result, probeErr
}

// StartAuthorization starts explicit OAuth authorization.
func (m *McpServerManager) StartAuthorization(name string) (mcpclient.McpOAuthAttemptView, error) {
	authorization, err := m.authorizationFor(name)
	if err != nil {
		return mcpclient.McpOAuthAttemptView{}, err
	}
	return authorization.Start()
}

// CancelAuthorization cancels the selected attempt and drains its work.
func (m *McpServerManager) CancelAuthorization(name string, id mcpclient.McpOAuthAttemptID) error {
	m.mu.Lock()
	record := m.instances[name]
	m.mu.Unlock()
	if record == nil || record.oauth == nil {
		return nil
	}
	return record.oauth.Cancel(id)
}

// SignOut drains authorization, probes, and connections before deleting the
// local grant; client registration is retained.
func (m *McpServerManager) SignOut(name string) error {
	record, entry, err := m.recordFor(name)
	if err != nil {
		return err
	}
	if entry.OAuth == nil || entry.Transport != mcpclient.TransportHTTP {
		return errors.New("mcp-manager: OAuth is not configured for this server")
	}
	provider, ok := cordis.Get(m.ctx, credentials.Key)
	if !ok {
		return errors.New("mcp-manager: OAuth requires a credentials provider")
	}
	key, err := credentials.ParseCredentialKey(credentialKeyOf(entry))
	if err != nil {
		return err
	}
	assertUnchanged := func() bool {
		m.mu.Lock()
		current := m.instances[name]
		m.mu.Unlock()
		return current == record && entryEqual(m.entries()[name], record.entrySnapshot)
	}
	m.mu.Lock()
	record.signingOut = true
	m.mu.Unlock()
	m.retire(record)
	func() {
		defer func() {
			m.mu.Lock()
			record.signingOut = false
			m.mu.Unlock()
		}()
		m.opMu.Lock()
		defer m.opMu.Unlock()
		if !assertUnchanged() {
			return
		}
		if !m.closeRecord(name, record) {
			return
		}
		_ = provider.DeleteRecord(key)
		m.mu.Lock()
		delete(m.instances, name)
		m.mu.Unlock()
		_ = m.remount(name)
	}()
	if !assertUnchanged() {
		return errors.New("mcp-manager: server configuration changed before sign-out")
	}
	if record.failure != nil {
		return errors.New("mcp-manager: sign-out requires completed connection and authorization cleanup")
	}
	return nil
}

func (m *McpServerManager) authorizationFor(name string) (*mcpclient.McpOAuthAuthorization, error) {
	record, entry, err := m.recordFor(name)
	if err != nil {
		return nil, err
	}
	config, err := m.clientConfig(name, entry)
	if err != nil {
		return nil, err
	}
	if config.Transport != mcpclient.TransportHTTP || config.OAuth == nil {
		return nil, errors.New("mcp-manager: OAuth is not configured for this server")
	}
	if record.oauth == nil {
		authorization, err := m.host.Authorization(config, func() {
			m.notifyStatus(name, m.currentStatus(name, m.entries()))
		})
		if err != nil {
			return nil, err
		}
		record.oauth = authorization
	}
	return record.oauth, nil
}

func (m *McpServerManager) recordFor(name string) (*managedRecord, McpManagedServerEntry, error) {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return nil, McpManagedServerEntry{}, errors.New("mcp-manager: the manager is disposed")
	}
	m.mu.Unlock()
	entry, ok := m.entries()[name]
	if !ok {
		return nil, McpManagedServerEntry{}, fmt.Errorf("mcp-manager: unknown server %q", name)
	}
	m.mu.Lock()
	record := m.instances[name]
	if record == nil {
		record = &managedRecord{entrySnapshot: entry, probes: map[*probeCancellation]bool{}}
		m.instances[name] = record
	}
	m.mu.Unlock()
	if record.retired || !entryEqual(entry, record.entrySnapshot) {
		return nil, McpManagedServerEntry{}, fmt.Errorf("mcp-manager: configuration for %q is changing", name)
	}
	if record.failure != nil {
		return nil, McpManagedServerEntry{}, fmt.Errorf("mcp-manager: cleanup for %q is incomplete; restart the Host", name)
	}
	return record, entry, nil
}

func (m *McpServerManager) retire(record *managedRecord) {
	m.mu.Lock()
	record.retired = true
	detach := record.detachStatus
	record.detachStatus = nil
	oauth := record.oauth
	probes := make([]context.CancelFunc, 0, len(record.probes))
	for handle := range record.probes {
		probes = append(probes, handle.cancel)
	}
	m.mu.Unlock()
	if detach != nil {
		detach()
	}
	if oauth != nil {
		oauth.Retire()
	}
	for _, cancel := range probes {
		cancel()
	}
}

// stop stops the service: refuses new operations and retires every record.
func (m *McpServerManager) Stop() {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	m.stopped = true
	records := make([]*managedRecord, 0, len(m.instances))
	for _, record := range m.instances {
		records = append(records, record)
	}
	m.mu.Unlock()
	m.stopLifetime()
	for _, record := range records {
		m.retire(record)
	}
	// Drain in-flight status dispatches before the fiber goes away, then drop
	// the subscriptions; a stopped manager accepts no new ones.
	m.statusEmits.Wait()
	m.status.clear()
}

// entriesChanged retires records whose entry changed or disappeared, then
// reconciles.
func (m *McpServerManager) entriesChanged(what string) {
	entries := m.entries()
	m.mu.Lock()
	records := make(map[string]*managedRecord, len(m.instances))
	for name, record := range m.instances {
		records[name] = record
	}
	m.mu.Unlock()
	for name, record := range records {
		if !entryEqual(record.entrySnapshot, entries[name]) {
			m.retire(record)
		}
	}
	m.changed()
	if err := m.reconcileOnce(); err != nil {
		m.ctx.Logger().Error("mcp-manager: "+what+" failed", nil)
		m.ctx.Logger().Error(DescribeError(err), nil)
	}
}

// changed wakes every watch stream.
func (m *McpServerManager) changed() {
	m.mu.Lock()
	watchers := make([]func(), 0, len(m.watchers))
	for watcher := range m.watchers {
		watchers = append(watchers, *watcher)
	}
	m.mu.Unlock()
	for _, notify := range watchers {
		notify()
	}
}

// reconcileOnce reconciles the live instance set against the current entries.
func (m *McpServerManager) reconcileOnce() error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	servers := m.entries()
	m.mu.Lock()
	records := make(map[string]*managedRecord, len(m.instances))
	for name, record := range m.instances {
		records[name] = record
	}
	m.mu.Unlock()
	for name, record := range records {
		entry, ok := servers[name]
		// retired is written by retire() under mu; read it the same way (the
		// initial-reconcile goroutine races a caller's Register/remove).
		m.mu.Lock()
		retired := record.retired
		m.mu.Unlock()
		if (!retired || m.isSigningOut(name)) && ok && entryEqual(entry, record.entrySnapshot) {
			continue
		}
		m.unmount(name, record)
	}
	m.mu.Lock()
	for name := range m.statuses {
		if _, ok := servers[name]; !ok {
			if _, live := m.instances[name]; !live {
				delete(m.statuses, name)
			}
		}
	}
	m.mu.Unlock()
	m.changed()
	for _, name := range m.entryOrder() {
		entry := servers[name]
		m.mu.Lock()
		record := m.instances[name]
		retired := record != nil && (record.retired || record.failure != nil)
		m.mu.Unlock()
		if retired {
			continue
		}
		if !entry.Enabled {
			m.setStatus(name, StatusDisabled)
			continue
		}
		if record != nil && record.instance != nil {
			continue
		}
		m.mount(name, entry, record)
	}
	return nil
}

func (m *McpServerManager) isSigningOut(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	record := m.instances[name]
	return record != nil && record.signingOut
}

func (m *McpServerManager) remount(name string) error {
	m.mu.Lock()
	record := m.instances[name]
	m.mu.Unlock()
	if record != nil && record.signingOut {
		if !m.closeRecord(name, record) {
			return fmt.Errorf("mcp-manager: cleanup for %q is incomplete; restart the Host", name)
		}
		return nil
	}
	if record != nil && !m.unmount(name, record) {
		return fmt.Errorf("mcp-manager: cleanup for %q is incomplete; restart the Host", name)
	}
	entry, ok := m.entries()[name]
	if !ok {
		return nil
	}
	m.mu.Lock()
	stopped := m.stopped
	m.mu.Unlock()
	if stopped {
		return nil
	}
	if !entry.Enabled {
		m.setStatus(name, StatusDisabled)
		return nil
	}
	m.mount(name, entry, nil)
	return nil
}

// mount mounts one entry's instance and starts publishing its status.
func (m *McpServerManager) mount(name string, entry McpManagedServerEntry, existing *managedRecord) {
	entries := m.entries()
	if m.stoppedNow() || !entryEqual(entries[name], entry) {
		return
	}
	record := existing
	m.mu.Lock()
	if record == nil {
		record = &managedRecord{entrySnapshot: entry, probes: map[*probeCancellation]bool{}}
	}
	record.entrySnapshot = entry
	m.instances[name] = record
	m.mu.Unlock()
	m.setStatus(name, McpManagedServerStatus{State: "connecting", Attempt: 0})
	config, err := m.clientConfig(name, entry)
	if err != nil {
		m.setStatus(name, McpManagedServerStatus{State: "failed", Reason: ReasonLoad, LastError: err.Error()})
		return
	}
	instance := m.host.Mount(config)
	m.mu.Lock()
	record.instance = instance
	m.mu.Unlock()
	cell, err := instance.Ready()
	if err != nil {
		m.mu.Lock()
		retired := record.retired
		m.mu.Unlock()
		if retired || m.stoppedNow() {
			return
		}
		// Both callers of mount (reconcileOnce and remount) already hold
		// opMu; taking it again here deadlocked on a server whose instance
		// failed to become ready.
		if m.unmount(name, record) {
			m.setStatus(name, McpManagedServerStatus{State: "failed", Reason: ReasonLoad, LastError: err.Error()})
		}
		return
	}
	m.mu.Lock()
	record.cell = cell
	m.mu.Unlock()
	publish := func() {
		m.mu.Lock()
		retired := record.retired
		failure := record.failure
		m.mu.Unlock()
		if retired {
			return
		}
		status := cell.Current()
		if status.State == "failed" && status.Reason == "unclosed-generation" {
			closure := cell.Closure()
			m.retainCleanupFailure(record, closure)
			if failure != nil {
				m.setStatus(name, McpManagedServerStatus{State: "failed", Reason: ReasonCleanup, Result: m.retainedFailure(record)})
			} else {
				m.setStatus(name, FromConnectionStatus(status))
			}
			return
		}
		if failure == nil {
			m.setStatus(name, FromConnectionStatus(status))
		}
	}
	detach := cell.OnChange(func(McpConnectionStatus mcpclient.McpConnectionStatus) { publish() })
	m.mu.Lock()
	record.detachStatus = detach
	m.mu.Unlock()
	publish()
}

func (m *McpServerManager) stoppedNow() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopped
}

// unmount closes one record and removes it.
func (m *McpServerManager) unmount(name string, record *managedRecord) bool {
	if !m.closeRecord(name, record) {
		return false
	}
	m.mu.Lock()
	delete(m.instances, name)
	m.mu.Unlock()
	return true
}

// closeRecord retires one record and awaits its instance, authorization, and
// probes.
func (m *McpServerManager) closeRecord(name string, record *managedRecord) bool {
	m.retire(record)
	m.mu.Lock()
	instance := record.instance
	oauth := record.oauth
	m.mu.Unlock()
	var closure *mcpclient.McpCloseResult
	if instance != nil {
		closure = instance.Dispose()
	}
	if oauth != nil {
		result := oauth.Dispose()
		if result.CleanupError != "" {
			m.retainCleanupFailure(record, result)
		}
	}
	if closure != nil && (!closure.CloseConfirmed || closure.CleanupError != "") {
		m.retainCleanupFailure(record, *closure)
	}
	if record.failure != nil {
		m.setStatus(name, McpManagedServerStatus{State: "failed", Reason: ReasonCleanup, Result: m.retainedFailure(record)})
		return false
	}
	m.mu.Lock()
	hasAttempt := record.oauth != nil && record.oauth.Current() != nil
	if hasAttempt {
		record.oauth = nil
	}
	m.mu.Unlock()
	if hasAttempt {
		m.notifyStatus(name, m.currentStatus(name, m.entries()))
	}
	return true
}

// retainCleanupFailure retains the first cleanup diagnostic and every
// unconfirmed transport closure.
func (m *McpServerManager) retainCleanupFailure(record *managedRecord, result mcpclient.McpCloseResult) {
	m.mu.Lock()
	defer m.mu.Unlock()
	combined := result
	if record.failure != nil {
		combined = *record.failure
		if result.CleanupError != "" && combined.CleanupError == "" {
			combined.CleanupError = result.CleanupError
		}
		combined.CloseConfirmed = result.CloseConfirmed && record.failure.CloseConfirmed
	}
	record.failure = &combined
}

func (m *McpServerManager) retainedFailure(record *managedRecord) *mcpclient.McpCloseResult {
	m.mu.Lock()
	defer m.mu.Unlock()
	if record.failure == nil {
		return nil
	}
	failure := *record.failure
	return &failure
}

// setStatus publishes one changed status.
func (m *McpServerManager) setStatus(name string, status McpManagedServerStatus) {
	if _, ok := m.entries()[name]; !ok {
		m.mu.Lock()
		_, live := m.instances[name]
		m.mu.Unlock()
		if !live {
			return
		}
	}
	m.mu.Lock()
	previous, had := m.statuses[name]
	if had && statusEqual(previous, status) {
		m.mu.Unlock()
		return
	}
	m.statuses[name] = status
	m.mu.Unlock()
	m.notifyStatus(name, status)
}

func (m *McpServerManager) currentStatus(name string, entries map[string]McpManagedServerEntry) McpManagedServerStatus {
	if entries == nil {
		entries = m.entries()
	}
	m.mu.Lock()
	status, ok := m.statuses[name]
	m.mu.Unlock()
	if ok {
		return status
	}
	entry, configured := entries[name]
	if configured && entry.Enabled {
		return McpManagedServerStatus{State: "connecting", Attempt: 0}
	}
	return StatusDisabled
}

// notifyStatus wakes watch streams and emits `mcp-manager/status`.
//
// DSH keeps the dispatch off the caller's stack
// (`void this.ctx.parallel(...).catch(...)`): a slow or failing listener can
// neither delay nor fail a status change. Failures are reported from the
// gateway (status_gateway.go) and never reach this manager's lifecycle.
func (m *McpServerManager) notifyStatus(name string, status McpManagedServerStatus) {
	// Register the dispatch under the same lock that Stop uses to refuse new
	// ones, so Stop's Wait never races a late Add.
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	m.statusEmits.Add(1)
	m.mu.Unlock()
	m.changed()
	go func() {
		defer m.statusEmits.Done()
		if failures := m.dispatchStatus(name, status); failures != nil {
			logStatusListenerFailure(m.ctx, failures)
		}
	}()
}

// waitStatusEmits blocks until every queued status dispatch finished (tests).
func (m *McpServerManager) waitStatusEmits() { m.statusEmits.Wait() }

// validateEntries rejects entries the manager could not act on.
func (m *McpServerManager) validateEntries(entries map[string]McpManagedServerEntry) error {
	oauthKeys := map[string]bool{}
	for _, name := range sortedEntryNames(entries) {
		entry := entries[name]
		path := "servers." + name
		if _, err := m.clientConfig(name, entry); err != nil {
			return err
		}
		if entry.OAuth != nil {
			if entry.Transport != mcpclient.TransportHTTP {
				return errors.New(path + ": OAuth requires streamable-http")
			}
			key := credentialKeyOf(entry)
			if _, err := credentials.ParseCredentialKey(key); err != nil {
				return fmt.Errorf("%s.oauth.credentialKey: %s", path, err.Error())
			}
			if oauthKeys[key] {
				return errors.New(path + ": OAuth credentialKey is already assigned to another server")
			}
			oauthKeys[key] = true
		}
		if entry.Transport == mcpclient.TransportStdio {
			if entry.Command == "" {
				return errors.New(path + `: a stdio server requires "command"`)
			}
			if entry.URL != "" {
				return errors.New(path + `: "url" is not a stdio field — remove it or set transport: streamable-http`)
			}
			if len(entry.Headers) > 0 {
				return errors.New(path + `: "headers" is not a stdio field — remove it or set transport: streamable-http`)
			}
			continue
		}
		if entry.URL == "" {
			return errors.New(path + `: a streamable-http server requires "url"`)
		}
		if entry.Command != "" {
			return errors.New(path + `: "command" is not a streamable-http field — remove it or set transport: stdio`)
		}
		if len(entry.Args) > 0 {
			return errors.New(path + `: "args" is not a streamable-http field — remove it or set transport: stdio`)
		}
		if len(entry.Env) > 0 {
			return errors.New(path + `: "env" is not a streamable-http field — remove it or set transport: stdio`)
		}
		if entry.Cwd != "" {
			return errors.New(path + `: "cwd" is not a streamable-http field — remove it or set transport: stdio`)
		}
	}
	return nil
}

// credentialKeyOf reads an entry's OAuth credential key.
func credentialKeyOf(entry McpManagedServerEntry) string {
	if entry.OAuth == nil {
		return ""
	}
	if value, ok := entry.OAuth["credentialKey"].(string); ok {
		return value
	}
	return ""
}

// clientConfig resolves an entry's client configuration through the host.
func (m *McpServerManager) clientConfig(name string, entry McpManagedServerEntry) (mcpclient.Config, error) {
	raw := map[string]any{
		"serverName":         name,
		"failOnStartupError": false,
		"expandTemplates":    true,
		"startupTimeoutMs":   entry.StartupTimeoutMs,
		"toolLoading":        entry.ToolLoading,
	}
	if entry.CloseTimeoutMs != nil {
		raw["closeTimeoutMs"] = *entry.CloseTimeoutMs
	}
	if entry.ToolCallTimeoutMs != nil {
		raw["toolCallTimeoutMs"] = *entry.ToolCallTimeoutMs
	}
	if entry.Reconnect != nil {
		raw["reconnect"] = reconnectValue(entry.Reconnect)
	}
	if entry.Transport == mcpclient.TransportStdio {
		raw["transport"] = mcpclient.TransportStdio
		raw["command"] = entry.Command
		raw["args"] = stringSliceValue(entry.Args)
		raw["env"] = stringMapValue(entry.Env)
		raw["cwd"] = entry.Cwd
	} else {
		raw["transport"] = mcpclient.TransportHTTP
		raw["url"] = entry.URL
		raw["headers"] = stringMapValue(entry.Headers)
		if entry.OAuth != nil {
			raw["oauth"] = entry.OAuth
		}
	}
	return m.host.Validate(raw, []string{"servers", name})
}

// reconnectValue renders a reconnect policy as the JSON object the resolver
// walks (a Go struct is opaque to schemastery).
func reconnectValue(config *mcpclient.ReconnectConfig) map[string]any {
	out := map[string]any{}
	if config.Enabled != nil {
		out["enabled"] = *config.Enabled
	}
	if config.InitialDelayMs != nil {
		out["initialDelayMs"] = *config.InitialDelayMs
	}
	if config.MaxDelayMs != nil {
		out["maxDelayMs"] = *config.MaxDelayMs
	}
	if config.MaxAttempts != nil {
		out["maxAttempts"] = *config.MaxAttempts
	}
	return out
}

// stringSliceValue renders a Go string slice as the JSON array the resolver
// walks (schemastery resolves []any, not typed slices).
func stringSliceValue(values []string) []any {
	out := make([]any, len(values))
	for index, value := range values {
		out[index] = value
	}
	return out
}

// stringMapValue renders a Go string map as the JSON object the resolver walks.
func stringMapValue(values map[string]string) map[string]any {
	out := make(map[string]any, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}

// entryEqual compares two resolved entries through their JSON encoding.
func entryEqual(left, right McpManagedServerEntry) bool {
	return reflectJSONEqual(left, right)
}

// statusEqual compares two statuses through their JSON encoding.
func statusEqual(left, right McpManagedServerStatus) bool {
	return reflectJSONEqual(left, right)
}

func reflectJSONEqual(left, right any) bool {
	leftEncoded, err := json.Marshal(left)
	if err != nil {
		return false
	}
	rightEncoded, err := json.Marshal(right)
	if err != nil {
		return false
	}
	return string(leftEncoded) == string(rightEncoded)
}

func sortedEntryNames(entries map[string]McpManagedServerEntry) []string {
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sortStrings(names)
	return names
}

func sortStrings(values []string) {
	for index := 1; index < len(values); index++ {
		for cursor := index; cursor > 0 && values[cursor] < values[cursor-1]; cursor-- {
			values[cursor], values[cursor-1] = values[cursor-1], values[cursor]
		}
	}
}

// combineContexts cancels when either parent cancels.
func combineContexts(left, right context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(right)
	go func() {
		select {
		case <-left.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// DescribeError flattens an error and its cause chain.
func DescribeError(err error) string {
	if err == nil {
		return "nil"
	}
	parts := []string{err.Error()}
	current := errors.Unwrap(err)
	for current != nil {
		parts = append(parts, current.Error())
		current = errors.Unwrap(current)
	}
	return strings.Join(parts, ", cause: ")
}

var _ = time.Second
var _ = gateway.Void{}
