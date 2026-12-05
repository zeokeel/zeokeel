// Port of DSH packages/experimental/forge/src/index.ts.
//
// Registry of code-host providers with provider-neutral change requests and
// shared status polling. Watchers of one change request share a single polling
// loop, which reads its snapshot while a snapshot watcher remains and its brief
// otherwise. Each forge has at most one snapshot fetch and one brief fetch in
// flight; each batches every due change request of that forge at its level, and
// those past the midpoint of the wait after a status, so change requests that
// became due at different times come to share one fetch. A fetch calls a
// provider that names a batch size once per that many change requests of a
// host, and settles the results of each call when it returns.

package forge

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"sync"
	stdtime "time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/util/timeout"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// ServiceName is the Cordis service name (`ctx.forge`).
const ServiceName = "forge"

// Key resolves `ctx.forge`.
var Key = cordis.NewServiceKey[*ForgeService](ServiceName)

// EventProvidersChanged announces a provider registration, replacement, or
// withdrawal after the registry changes. Args: [forge string].
const EventProvidersChanged = "forge/providers-changed"

// EventReviewChanged announces a review change the host accepted through this
// service: a thread or pending-review write, a submitted review, or a viewed
// mark. Args: [ChangeRequestRef, ForgeReviewChange].
const EventReviewChanged = "forge/review-changed"

// FetchTimeoutCode is the deadline code of one provider fetch.
const FetchTimeoutCode = "FORGE_FETCH_TIMEOUT"

// ConfigSchema is `ForgeService.Config` (DSH defaults, milliseconds).
var ConfigSchema = schemastery.Object(
	schemastery.Field("activeIntervalMs", schemastery.Number().Default(float64(15_000))),
	schemastery.Field("idleIntervalMs", schemastery.Number().Default(float64(60_000))),
	schemastery.Field("maxBackoffMs", schemastery.Number().Default(float64(600_000))),
	schemastery.Field("fetchTimeoutMs", schemastery.Number().Default(float64(30_000))),
)

// Plugin is the `@deepseek-ai/dsh-experimental-forge` Loader row.
type Plugin struct{}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return ServiceName }

// ConfigSchema implements the configurable plugin protocol.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate loads the registry with the process clock.
func (*Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	return Activate(ctx, SystemClock{}, value)
}

// ActivateOptions overrides the runtime seams of Activate.
type ActivateOptions struct {
	// Clock is the wall clock and timer source (nil = SystemClock).
	Clock Clock
	// Config is the decoded configuration; zero values are replaced by the
	// DSH defaults.
	Config *Config
}

// Activate loads the registry with an explicit clock and configuration. Tests
// use it to drive polling deterministically.
func Activate(ctx cordis.Context, clock Clock, value cordis.Value) error {
	validated, err := ConfigSchema.Validate(value)
	if err != nil {
		return err
	}
	var config Config
	if err := schemastery.Decode(validated, &config); err != nil {
		return err
	}
	return ActivateWith(ctx, ActivateOptions{Clock: clock, Config: &config})
}

// ActivateWith loads the registry.
func ActivateWith(ctx cordis.Context, options ActivateOptions) error {
	clock := options.Clock
	if clock == nil {
		clock = SystemClock{}
	}
	config := Config{ActiveIntervalMs: 15_000, IdleIntervalMs: 60_000, MaxBackoffMs: 600_000, FetchTimeoutMs: 30_000}
	if options.Config != nil {
		config = *options.Config
	}
	intervals, err := resolveConfig(config)
	if err != nil {
		return err
	}
	lifetime, stop := context.WithCancelCause(context.Background())
	s := &ForgeService{
		ctx:       ctx,
		clock:     clock,
		config:    intervals,
		providers: map[string]*registration{},
		watches:   map[ChangeRequestKey]*watch{},
		fetching:  map[string]bool{},
		lifetime:  lifetime,
		stop:      stop,
	}
	if _, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() { s.dispose() }}
	}); err != nil {
		return err
	}
	_, err = ctx.Provide(Key, s)
	return err
}

// ResolvedConfig is the validated configuration in milliseconds.
type ResolvedConfig struct {
	PollIntervals
	FetchTimeoutMs int64
}

// resolveConfig validates the DSH cadence bounds.
func resolveConfig(config Config) (ResolvedConfig, error) {
	values := []struct {
		key   string
		value float64
	}{
		{"activeIntervalMs", config.ActiveIntervalMs},
		{"idleIntervalMs", config.IdleIntervalMs},
		{"maxBackoffMs", config.MaxBackoffMs},
		{"fetchTimeoutMs", config.FetchTimeoutMs},
	}
	resolved := ResolvedConfig{}
	for _, field := range values {
		if field.value != math.Trunc(field.value) || math.IsInf(field.value, 0) || math.IsNaN(field.value) ||
			field.value <= 0 || field.value > maxSafeInteger || field.value > timeout.MaxTimerDelayMs {
			return ResolvedConfig{}, fmt.Errorf("forge: %s must be a positive integer no greater than %d", field.key, timeout.MaxTimerDelayMs)
		}
		switch field.key {
		case "activeIntervalMs":
			resolved.ActiveIntervalMs = int64(field.value)
		case "idleIntervalMs":
			resolved.IdleIntervalMs = int64(field.value)
		case "maxBackoffMs":
			resolved.MaxBackoffMs = int64(field.value)
		case "fetchTimeoutMs":
			resolved.FetchTimeoutMs = int64(field.value)
		}
	}
	if resolved.MaxBackoffMs < resolved.ActiveIntervalMs {
		return ResolvedConfig{}, errors.New("forge: maxBackoffMs must be greater than or equal to activeIntervalMs")
	}
	return resolved, nil
}

const maxSafeInteger = 1<<53 - 1

// statusLevel is what a poll reads: the brief of a change request, or the
// snapshot that holds it.
type statusLevel int

const (
	levelBrief statusLevel = iota
	levelSnapshot
)

func (l statusLevel) String() string {
	if l == levelSnapshot {
		return "snapshot"
	}
	return "brief"
}

// laneOf names the fetch lane of one forge at one level; a level holds no
// colon, so no two lanes share a name.
func laneOf(forge string, level statusLevel) string { return level.String() + ":" + forge }

// registration is one admitted provider and the calls it still owes.
type registration struct {
	provider Provider
	lifetime context.Context
	cancel   context.CancelCauseFunc
	pending  *tasks
}

// snapshotWatcher and briefWatcher keep DSH's Set insertion order.
type snapshotWatcher struct {
	id uint64
	fn ChangeRequestListener
}

type briefWatcher struct {
	id uint64
	fn ChangeRequestBriefListener
}

// watch is the polling state of one change request.
type watch struct {
	key            ChangeRequestKey
	ref            ChangeRequestRef
	listeners      []snapshotWatcher
	briefListeners []briefWatcher
	// latest is the result of the latest snapshot poll; it stays while only
	// brief watchers remain.
	latest *ChangeRequestUpdate
	// dueAt is when the next poll runs; nil while in flight or after a
	// terminal state.
	dueAt *int64
	// joinAt is the midpoint of the wait after a status, from which a poll of
	// the same lane also reads this change request.
	joinAt *int64
	// reading is the level of the poll in flight, or -1 when none.
	reading int
	// polledAt is when the latest poll at either level started.
	polledAt *int64
	// unknownMergeability says whether the latest status reported an unknown
	// mergeability.
	unknownMergeability bool
	// expectingUntil keeps polls at the active interval after an announced
	// change.
	expectingUntil *int64
	failures       int
	// staleHead is the head whose stale read last polled at once.
	staleHead *string
}

// levelOf is the level polls of a watch read at.
func levelOf(w *watch) statusLevel {
	if len(w.listeners) > 0 {
		return levelSnapshot
	}
	return levelBrief
}

// ForgeService is the registry of forge providers (`ctx.forge`).
type ForgeService struct {
	ctx    cordis.Context
	clock  Clock
	config ResolvedConfig

	mu        sync.Mutex
	providers map[string]*registration
	order     []string
	watches   map[ChangeRequestKey]*watch
	keys      []ChangeRequestKey
	fetching  map[string]bool
	timer     Timer
	nextID    uint64
	disposed  bool
	chainMu   sync.Mutex
	chainTail chan struct{}
	lifetime  context.Context
	stop      context.CancelCauseFunc
	pending   tasks
}

// Now is the service clock (`Date.now()`).
func (s *ForgeService) Now() int64 { return s.clock.Now() }

// Register registers the provider of one forge family as an effect on the
// calling fiber. Watches of that forge receive an `unavailable` failure when the
// registration ends. Unregistering cancels and awaits its in-flight calls.
func (s *ForgeService) Register(ctx cordis.Context, provider Provider) (*RegistrationHandle, error) {
	forge := provider.Forge()
	s.mu.Lock()
	if _, exists := s.providers[forge]; exists {
		s.mu.Unlock()
		return nil, fmt.Errorf("forge: a provider for %q is already registered", forge)
	}
	admitted, err := s.admitLocked(provider)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	held := admitted
	var replaced []*registration
	var heldMu sync.Mutex
	disposer, err := ctx.Effect(func() cordis.Effect {
		return cordis.Effect{func() {
			s.withdraw(forge, &held, &heldMu, &replaced)
		}}
	})
	if err != nil {
		s.withdraw(forge, &held, &heldMu, &replaced)
		return nil, err
	}
	handle := &RegistrationHandle{}
	handle.Unregister = func() { disposer.Dispose() }
	handle.Replace = func(next Provider) error {
		if next.Forge() != forge {
			return fmt.Errorf("forge: the registration of %q cannot serve %q", forge, next.Forge())
		}
		heldMu.Lock()
		defer heldMu.Unlock()
		if held == nil {
			return fmt.Errorf("forge: the withdrawn registration of %q cannot replace its provider", forge)
		}
		s.mu.Lock()
		previous := held
		admitted, err := s.admitLocked(next)
		s.mu.Unlock()
		if err != nil {
			return err
		}
		held = admitted
		previous.cancel(fmt.Errorf(`forge: provider %q was replaced`, forge))
		replaced = append(replaced, previous)
		return nil
	}
	return handle, nil
}

// withdraw removes one registration: DSH's effect cleanup.
func (s *ForgeService) withdraw(forge string, held **registration, heldMu *sync.Mutex, replaced *[]*registration) {
	heldMu.Lock()
	entry := *held
	if entry != nil {
		*held = nil
	}
	retired := append([]*registration{}, (*replaced)...)
	*replaced = nil
	heldMu.Unlock()
	if entry == nil {
		return
	}
	s.mu.Lock()
	if s.providers[forge] == entry {
		delete(s.providers, forge)
		for index, name := range s.order {
			if name == forge {
				s.order = append(s.order[:index:index], s.order[index+1:]...)
				break
			}
		}
	}
	entry.cancel(fmt.Errorf(`forge: provider %q was unregistered`, forge))
	var updates []func()
	for _, w := range s.watchedLocked(func(w *watch) bool { return w.ref.Repository.Forge == forge }) {
		updates = append(updates, s.settleLocked(w, outcome{failure: s.missing(forge), level: levelOf(w)}, nil)...)
	}
	s.scheduleLocked()
	s.mu.Unlock()
	s.providersChanged(forge)
	entry.pending.closeAndWait()
	for _, previous := range retired {
		previous.pending.closeAndWait()
	}
	for _, update := range updates {
		update()
	}
}

// admitLocked validates a provider and makes it the provider of its family.
func (s *ForgeService) admitLocked(provider Provider) (*registration, error) {
	if batcher, ok := provider.(SnapshotBatcher); ok {
		if size, declared := batcher.SnapshotBatchSize(); declared && size <= 0 {
			return nil, fmt.Errorf(`forge: snapshotBatchSize of the %q provider must be a positive safe integer`, provider.Forge())
		}
	}
	if batcher, ok := provider.(BriefBatcher); ok {
		if size, declared := batcher.BriefBatchSize(); declared && size <= 0 {
			return nil, fmt.Errorf(`forge: briefBatchSize of the %q provider must be a positive safe integer`, provider.Forge())
		}
	}
	for _, name := range s.order {
		other := s.providers[name]
		if other.provider.Forge() == provider.Forge() {
			continue
		}
		taken := map[string]bool{}
		for _, host := range other.provider.Hosts() {
			taken[lower(host)] = true
		}
		for _, host := range provider.Hosts() {
			if taken[lower(host)] {
				return nil, fmt.Errorf(`forge: host %q is already served by the %q provider`, host, other.provider.Forge())
			}
		}
	}
	lifetime, cancel := context.WithCancelCause(context.Background())
	registration := &registration{provider: provider, lifetime: lifetime, cancel: cancel, pending: &tasks{}}
	forge := provider.Forge()
	if _, exists := s.providers[forge]; !exists {
		s.order = append(s.order, forge)
	}
	s.providers[forge] = registration
	now := s.clock.Now()
	for _, w := range s.watchedLocked(func(w *watch) bool { return w.ref.Repository.Forge == forge }) {
		w.dueAt = &now
	}
	s.scheduleLocked()
	s.providersChanged(forge)
	return registration, nil
}

// Describe names a forge family and its change requests for readers.
func (s *ForgeService) Describe(forge string) (ForgeDescription, bool) {
	s.mu.Lock()
	registration, ok := s.providers[forge]
	s.mu.Unlock()
	if !ok {
		return ForgeDescription{}, false
	}
	provider := registration.provider
	return ForgeDescription{Forge: forge, Label: provider.Label(), ChangeRequestNoun: provider.ChangeRequestNoun()}, true
}

// RepositoryFromRemote maps a Git remote URL through the provider of its host.
func (s *ForgeService) RepositoryFromRemote(url string) (ForgeRepository, bool) {
	for _, provider := range s.providersInOrder() {
		if repository, ok := provider.MapRemote(url); ok {
			return repository, true
		}
	}
	return ForgeRepository{}, false
}

// ChangeRequestFromURL maps a change request web URL through its provider.
func (s *ForgeService) ChangeRequestFromURL(url string) (ChangeRequestRef, bool) {
	for _, provider := range s.providersInOrder() {
		if ref, ok := provider.ChangeRequestFromURL(url); ok {
			return ref, true
		}
	}
	return ChangeRequestRef{}, false
}

// ChangeRequestURL builds the canonical web URL of a change request.
func (s *ForgeService) ChangeRequestURL(ref ChangeRequestRef) (string, error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return "", err
	}
	return registration.provider.ChangeRequestURL(ref), nil
}

// FindByHead finds open change requests whose head is `branch`.
func (s *ForgeService) FindByHead(signal context.Context, repository ForgeRepository, branch string) ([]ChangeRequestRef, error) {
	registration, err := s.registration(repository.Forge)
	if err != nil {
		return nil, err
	}
	return invoke(s, registration, signal, func(op context.Context) ([]ChangeRequestRef, error) {
		return registration.provider.FindByHead(op, repository, branch)
	})
}

// Readiness reports whether a provider can reach one host.
func (s *ForgeService) Readiness(signal context.Context, forge, host string) (ForgeReadiness, error) {
	registration, err := s.registration(forge)
	if err != nil {
		return ForgeReadiness{}, err
	}
	return invoke(s, registration, signal, func(op context.Context) (ForgeReadiness, error) {
		return registration.provider.Readiness(op, host)
	})
}

// MarkReady marks a draft change request ready for review, then polls it at
// once when it is watched.
func (s *ForgeService) MarkReady(signal context.Context, ref ChangeRequestRef) (*ForgeActionFailure, error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return nil, err
	}
	failure, err := invoke(s, registration, signal, func(op context.Context) (*ForgeActionFailure, error) {
		return registration.provider.MarkReady(op, ref)
	})
	if err != nil {
		return nil, err
	}
	s.Refresh(ref, nil)
	return failure, nil
}

// Merge merges a change request while its head is still `request.HeadSha`.
func (s *ForgeService) Merge(signal context.Context, ref ChangeRequestRef, request MergeRequest) (*ForgeActionFailure, error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return nil, err
	}
	failure, err := invoke(s, registration, signal, func(op context.Context) (*ForgeActionFailure, error) {
		return registration.provider.Merge(op, ref, request)
	})
	if err != nil {
		return nil, err
	}
	s.Refresh(ref, nil)
	return failure, nil
}

// RerunChecks reruns the failed checks of a head commit.
func (s *ForgeService) RerunChecks(signal context.Context, ref ChangeRequestRef, request ForgeRerunRequest) (*ForgeActionFailure, error) {
	return s.act(ref, signal, "reruns no checks",
		func(provider Provider) (func(context.Context) (*ForgeActionFailure, error), bool) {
			rerunner, ok := provider.(ChecksRerunner)
			if !ok {
				return nil, false
			}
			return func(op context.Context) (*ForgeActionFailure, error) {
				return rerunner.RerunChecks(op, ref, request)
			}, true
		})
}

// RequestReviews asks reviews of a change request from more reviewers.
func (s *ForgeService) RequestReviews(signal context.Context, ref ChangeRequestRef, request ForgeReviewersRequest) (*ForgeActionFailure, error) {
	return s.act(ref, signal, "requests no reviews",
		func(provider Provider) (func(context.Context) (*ForgeActionFailure, error), bool) {
			requester, ok := provider.(ReviewRequester)
			if !ok {
				return nil, false
			}
			return func(op context.Context) (*ForgeActionFailure, error) {
				return requester.RequestReviews(op, ref, request)
			}, true
		})
}

// ReviewerCandidates lists accounts a review can be requested from.
func (s *ForgeService) ReviewerCandidates(signal context.Context, ref ChangeRequestRef, query string) (Result[[]ForgeReviewerCandidate], error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return Result[[]ForgeReviewerCandidate]{}, err
	}
	return invoke(s, registration, signal, func(op context.Context) (Result[[]ForgeReviewerCandidate], error) {
		requester, ok := registration.provider.(ReviewRequester)
		if !ok {
			return Failed[[]ForgeReviewerCandidate](ForgeFailure{Code: FailureUnsupported, Message: "This provider requests no reviews"}), nil
		}
		return requester.ReviewerCandidates(op, ref, query), nil
	})
}

// UpdateBranch brings the base branch's new commits into the head branch.
func (s *ForgeService) UpdateBranch(signal context.Context, ref ChangeRequestRef, request BranchUpdateRequest) (*ForgeActionFailure, error) {
	return s.act(ref, signal, "updates no branches",
		func(provider Provider) (func(context.Context) (*ForgeActionFailure, error), bool) {
			updater, ok := provider.(BranchUpdater)
			if !ok {
				return nil, false
			}
			return func(op context.Context) (*ForgeActionFailure, error) {
				return updater.UpdateBranch(op, ref, request)
			}, true
		})
}

// SetAutoMerge turns the host's automatic merge on or off.
func (s *ForgeService) SetAutoMerge(signal context.Context, ref ChangeRequestRef, request AutoMergeRequest) (*ForgeActionFailure, error) {
	return s.act(ref, signal, "sets no automatic merge",
		func(provider Provider) (func(context.Context) (*ForgeActionFailure, error), bool) {
			merger, ok := provider.(AutoMerger)
			if !ok {
				return nil, false
			}
			return func(op context.Context) (*ForgeActionFailure, error) {
				return merger.SetAutoMerge(op, ref, request)
			}, true
		})
}

// FetchChecks reads complete check details independently of periodic polling.
func (s *ForgeService) FetchChecks(signal context.Context, ref ChangeRequestRef) (Result[ChangeRequestSnapshot], error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return Result[ChangeRequestSnapshot]{}, err
	}
	deadline, cancel := s.deadline(signal, s.config.FetchTimeoutMs)
	defer cancel()
	return invoke(s, registration, deadline, func(op context.Context) (Result[ChangeRequestSnapshot], error) {
		fetcher, ok := registration.provider.(ChecksFetcher)
		if !ok {
			return Failed[ChangeRequestSnapshot](ForgeFailure{Code: FailureUnavailable, Message: "This provider does not support complete check reads"}), nil
		}
		return fetcher.FetchChecks(op, ref), nil
	})
}

// Diff reads the changes of a change request at one head commit. The first
// `stale` failure at a head polls a watched change request again at once.
func (s *ForgeService) Diff(signal context.Context, ref ChangeRequestRef, headSha string) (Result[string], error) {
	base := s.baseShaOf(ref, headSha)
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return Result[string]{}, err
	}
	result, err := invoke(s, registration, signal, func(op context.Context) (Result[string], error) {
		return registration.provider.Diff(op, ref, headSha, base), nil
	})
	if err != nil {
		return Result[string]{}, err
	}
	if result.Failure != nil {
		s.staleRead(ref, headSha, result.Failure.Code)
	}
	return result, nil
}

// baseShaOf is the latest status's base commit when it names `headSha`.
func (s *ForgeService) baseShaOf(ref ChangeRequestRef, headSha string) *string {
	s.mu.Lock()
	w := s.watches[ChangeRequestKeyOf(ref)]
	var base *string
	if w != nil && w.latest != nil && w.latest.Snapshot != nil && w.latest.Snapshot.HeadSha == headSha {
		base = w.latest.Snapshot.BaseSha
	}
	s.mu.Unlock()
	return base
}

// ReadReview reads the review threads of a change request at one head commit.
func (s *ForgeService) ReadReview(signal context.Context, ref ChangeRequestRef, headSha string) (Result[ForgeReviewData], error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return Result[ForgeReviewData]{}, err
	}
	result, err := invoke(s, registration, signal, func(op context.Context) (Result[ForgeReviewData], error) {
		reader, ok := registration.provider.(ReviewReader)
		if !ok {
			return Failed[ForgeReviewData](ForgeFailure{Code: FailureUnsupported, Message: "This provider does not support review reads"}), nil
		}
		return reader.ReadReview(op, ref, headSha), nil
	})
	if err != nil {
		return Result[ForgeReviewData]{}, err
	}
	if result.Failure != nil {
		s.staleRead(ref, headSha, result.Failure.Code)
	}
	return result, nil
}

// WriteReview writes to the review threads or the pending review of a change
// request while its head is still `write.HeadSha`.
func (s *ForgeService) WriteReview(signal context.Context, ref ChangeRequestRef, write ForgeReviewWrite) (ForgeReviewWriteResult, error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return ForgeReviewWriteResult{}, err
	}
	result, err := invoke(s, registration, signal, func(op context.Context) (ForgeReviewWriteResult, error) {
		writer, ok := registration.provider.(ReviewWriter)
		if !ok {
			return ForgeReviewWriteResult{OK: false, Code: string(FailureUnsupported), Message: "This provider does not support review writes"}, nil
		}
		return writer.WriteReview(op, ref, write), nil
	})
	if err != nil {
		return ForgeReviewWriteResult{}, err
	}
	switch {
	case !result.OK && result.Code == string(FailureStale):
		s.staleRead(ref, write.HeadSha, FailureStale)
	case result.OK || result.Code != string(FailureUnsupported):
		s.Refresh(ref, nil)
	}
	if result.OK {
		s.reviewChanged(ref, ForgeReviewChange{Kind: "write", Write: write.Kind, HeadSha: write.HeadSha})
	}
	return result, nil
}

// ViewedFiles reads the signed-in user's viewed marks at one head commit; both
// pointers are nil when the provider keeps no viewed marks.
func (s *ForgeService) ViewedFiles(signal context.Context, ref ChangeRequestRef, headSha string) (*ForgeViewedFiles, *ForgeFailure, error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return nil, nil, err
	}
	viewer, ok := registration.provider.(ViewedFilesService)
	if !ok {
		return nil, nil, nil
	}
	result, err := invoke(s, registration, signal, func(op context.Context) (Result[ForgeViewedFiles], error) {
		return viewer.ViewedFiles(op, ref, headSha), nil
	})
	if err != nil {
		return nil, nil, err
	}
	if result.Failure != nil {
		s.staleRead(ref, headSha, result.Failure.Code)
		return nil, result.Failure, nil
	}
	value := result.Value
	return &value, nil, nil
}

// SetViewed sets or clears the signed-in user's viewed mark on one file.
func (s *ForgeService) SetViewed(signal context.Context, ref ChangeRequestRef, request ForgeViewedRequest) (*ForgeActionFailure, error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return nil, err
	}
	failure, err := invoke(s, registration, signal, func(op context.Context) (*ForgeActionFailure, error) {
		viewer, ok := registration.provider.(ViewedFilesService)
		if !ok {
			return &ForgeActionFailure{Code: ActionFailed, Message: "This provider keeps no viewed marks"}, nil
		}
		return viewer.SetViewed(op, ref, request)
	})
	if err != nil {
		return nil, err
	}
	if failure != nil && failure.Code == ActionStale {
		s.staleRead(ref, request.HeadSha, FailureStale)
	}
	if failure == nil {
		s.reviewChanged(ref, ForgeReviewChange{Kind: "viewed", Path: request.Path, Viewed: request.Viewed, HeadSha: request.HeadSha})
	}
	return failure, nil
}

// Commits lists the commits of a change request at its current head; the
// result is nil when the provider does not read commits.
func (s *ForgeService) Commits(signal context.Context, ref ChangeRequestRef) (*ForgeCommitList, *ForgeFailure, error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return nil, nil, err
	}
	reader, ok := registration.provider.(CommitsReader)
	if !ok {
		return nil, nil, nil
	}
	result, err := invoke(s, registration, signal, func(op context.Context) (Result[ForgeCommitList], error) {
		return reader.Commits(op, ref), nil
	})
	if err != nil {
		return nil, nil, err
	}
	if result.Failure != nil {
		return nil, result.Failure, nil
	}
	value := result.Value
	return &value, nil, nil
}

// Compare reads the changes between two commits of a repository.
func (s *ForgeService) Compare(signal context.Context, ref ChangeRequestRef, base, head string) (Result[string], error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return Result[string]{}, err
	}
	return invoke(s, registration, signal, func(op context.Context) (Result[string], error) {
		reader, ok := registration.provider.(CommitsReader)
		if !ok {
			return Failed[string](ForgeFailure{Code: FailureUnavailable, Message: "This provider does not read commits"}), nil
		}
		return reader.Compare(op, ref, base, head), nil
	})
}

// MergeBase finds the merge base of two commits of a repository.
func (s *ForgeService) MergeBase(signal context.Context, ref ChangeRequestRef, base, head string) (Result[string], error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return Result[string]{}, err
	}
	return invoke(s, registration, signal, func(op context.Context) (Result[string], error) {
		reader, ok := registration.provider.(MergeBaseReader)
		if !ok {
			return Failed[string](ForgeFailure{Code: FailureUnsupported, Message: "This provider does not name merge bases"}), nil
		}
		return reader.MergeBase(op, ref, base, head), nil
	})
}

// ViewerSources lists the viewer lists every registered provider offers, in
// registration order.
func (s *ForgeService) ViewerSources() []ForgeViewerSource {
	sources := []ForgeViewerSource{}
	s.mu.Lock()
	providers := s.providersInOrderLocked()
	s.mu.Unlock()
	for _, provider := range providers {
		lister, ok := provider.(ViewerLister)
		if !ok {
			continue
		}
		capability := lister.ViewerCapability()
		sources = append(sources, ForgeViewerSource{Forge: provider.Forge(), ForgeViewerCapability: capability})
	}
	return sources
}

// ListForViewer reads one list of open change requests involving the user.
func (s *ForgeService) ListForViewer(signal context.Context, forgeName string, query ForgeViewerQuery) (Result[ForgeViewerList], error) {
	registration, err := s.registration(forgeName)
	if err != nil {
		return Result[ForgeViewerList]{}, err
	}
	return invoke(s, registration, signal, func(op context.Context) (Result[ForgeViewerList], error) {
		reads, failure := viewerReads(registration.provider, query.Host, &query.Filter)
		if failure != nil {
			return Result[ForgeViewerList]{Failure: failure}, nil
		}
		return reads.list(op, query), nil
	})
}

// CountForViewer counts the change requests in each viewer list on one host.
func (s *ForgeService) CountForViewer(signal context.Context, forgeName, host string) (Result[map[ForgeViewerFilter]int], error) {
	registration, err := s.registration(forgeName)
	if err != nil {
		return Result[map[ForgeViewerFilter]int]{}, err
	}
	return invoke(s, registration, signal, func(op context.Context) (Result[map[ForgeViewerFilter]int], error) {
		reads, failure := viewerReads(registration.provider, host, nil)
		if failure != nil {
			return Result[map[ForgeViewerFilter]int]{Failure: failure}, nil
		}
		return reads.count(op, host), nil
	})
}

// ReadDescription reads the description and labels of a change request.
func (s *ForgeService) ReadDescription(signal context.Context, ref ChangeRequestRef) (Result[ChangeRequestDescription], error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return Result[ChangeRequestDescription]{}, err
	}
	return invoke(s, registration, signal, func(op context.Context) (Result[ChangeRequestDescription], error) {
		reader, ok := registration.provider.(DescriptionReader)
		if !ok {
			return Failed[ChangeRequestDescription](ForgeFailure{Code: FailureUnsupported, Message: "This provider does not read descriptions"}), nil
		}
		return reader.ReadDescription(op, ref), nil
	})
}

// ReadActivity reads the activity of a change request.
func (s *ForgeService) ReadActivity(signal context.Context, ref ChangeRequestRef) (Result[ChangeRequestActivity], error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return Result[ChangeRequestActivity]{}, err
	}
	return invoke(s, registration, signal, func(op context.Context) (Result[ChangeRequestActivity], error) {
		reader, ok := registration.provider.(ActivityReader)
		if !ok {
			return Failed[ChangeRequestActivity](ForgeFailure{Code: FailureUnsupported, Message: "This provider does not read activity"}), nil
		}
		return reader.ReadActivity(op, ref), nil
	})
}

// AddComment adds a comment to a change request's conversation, then polls it
// at once when it is watched.
func (s *ForgeService) AddComment(signal context.Context, ref ChangeRequestRef, body string) (*ForgeActionFailure, error) {
	return s.act(ref, signal, "adds no comments",
		func(provider Provider) (func(context.Context) (*ForgeActionFailure, error), bool) {
			commenter, ok := provider.(Commenter)
			if !ok {
				return nil, false
			}
			return func(op context.Context) (*ForgeActionFailure, error) {
				return commenter.AddComment(op, ref, body)
			}, true
		})
}

// SubmitReview publishes one comment or a completed review, then refreshes the
// watched status.
func (s *ForgeService) SubmitReview(signal context.Context, ref ChangeRequestRef, request ForgeReviewRequest) (ForgeReviewResult, error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return ForgeReviewResult{}, err
	}
	result, err := invoke(s, registration, signal, func(op context.Context) (ForgeReviewResult, error) {
		submitter, ok := registration.provider.(ReviewSubmitter)
		if !ok {
			return ForgeReviewResult{OK: false, Code: string(FailureUnsupported), Message: "This provider does not support review submission"}, nil
		}
		return submitter.SubmitReview(op, ref, request), nil
	})
	if err != nil {
		return ForgeReviewResult{}, err
	}
	s.Refresh(ref, nil)
	if result.OK {
		s.reviewChanged(ref, ForgeReviewChange{Kind: "submit", HeadSha: request.HeadSha})
	}
	return result, nil
}

// FileText reads the text of one file at a commit of a repository.
func (s *ForgeService) FileText(signal context.Context, ref ChangeRequestRef, commit, path string) (Result[string], error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return Result[string]{}, err
	}
	return invoke(s, registration, signal, func(op context.Context) (Result[string], error) {
		return registration.provider.FileText(op, ref, commit, path), nil
	})
}

// FileURL builds the web page of one file at a commit of a repository.
func (s *ForgeService) FileURL(ref ChangeRequestRef, commit, path string) (string, error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return "", err
	}
	return registration.provider.FileURL(ref, commit, path), nil
}

// Watch watches the snapshot of one change request as an effect on the calling
// fiber. Its first snapshot watcher polls it at once, and a later one does when
// `options.MaxAgeMs` is given and the latest result is older.
func (s *ForgeService) Watch(ctx cordis.Context, ref ChangeRequestRef, listener ChangeRequestListener, options *ChangeRequestWatchOptions) (*cordis.Disposer, error) {
	return ctx.Effect(func() cordis.Effect {
		now := s.clock.Now()
		s.mu.Lock()
		w := s.openLocked(ref, watchTiming{dueAt: &now})
		latest := w.latest
		outdated := false
		if latest == nil {
			outdated = len(w.listeners) == 0
		} else if options != nil && options.MaxAgeMs != nil {
			outdated = now-latest.FetchedAt > *options.MaxAgeMs
		}
		s.nextID++
		id := s.nextID
		w.listeners = append(w.listeners, snapshotWatcher{id: id, fn: listener})
		// A snapshot poll in flight answers a watcher that joins it.
		if outdated && w.reading != int(levelSnapshot) {
			w.dueAt = &now
		}
		s.scheduleLocked()
		s.mu.Unlock()
		return cordis.Effect{func() {
			s.mu.Lock()
			for index, entry := range w.listeners {
				if entry.id == id {
					w.listeners = append(w.listeners[:index:index], w.listeners[index+1:]...)
					break
				}
			}
			s.closeLocked(w)
			s.mu.Unlock()
		}}
	})
}

// WatchBrief watches the brief of one change request as an effect on the
// calling fiber. Listeners receive the brief of every later poll result.
func (s *ForgeService) WatchBrief(ctx cordis.Context, ref ChangeRequestRef, listener ChangeRequestBriefListener, known *ChangeRequestKnownState) (*cordis.Disposer, error) {
	return ctx.Effect(func() cordis.Effect {
		now := s.clock.Now()
		timing := watchTiming{dueAt: &now}
		if known != nil {
			status := ChangeRequestBrief{State: known.State, Mergeability: known.Mergeability, ChecksRollup: known.ChecksRollup}
			delay, polls := NextPollDelay(status, s.config.PollIntervals, false)
			wait := waitOf(known.FetchedAt, delay, polls)
			polledAt := known.FetchedAt
			timing = watchTiming{dueAt: wait.dueAt, joinAt: wait.joinAt, polledAt: &polledAt, unknownMergeability: known.Mergeability == Unknown}
		}
		s.mu.Lock()
		w := s.openLocked(ref, timing)
		s.nextID++
		id := s.nextID
		w.briefListeners = append(w.briefListeners, briefWatcher{id: id, fn: listener})
		s.scheduleLocked()
		s.mu.Unlock()
		return cordis.Effect{func() {
			s.mu.Lock()
			for index, entry := range w.briefListeners {
				if entry.id == id {
					w.briefListeners = append(w.briefListeners[:index:index], w.briefListeners[index+1:]...)
					break
				}
			}
			s.closeLocked(w)
			s.mu.Unlock()
		}}
	})
}

// Refresh polls a watched change request at once, including after a terminal
// state. With `options.MaxAgeMs`, a status started within that age is left
// alone, and so is a merged change request.
func (s *ForgeService) Refresh(ref ChangeRequestRef, options *ChangeRequestWatchOptions) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.watches[ChangeRequestKeyOf(ref)]
	if !ok {
		return
	}
	now := s.clock.Now()
	if options != nil && options.MaxAgeMs != nil {
		// Only a merged change request has no poll scheduled while none is in
		// flight.
		if w.dueAt == nil && w.reading < 0 {
			return
		}
		if w.polledAt != nil && now-*w.polledAt <= *options.MaxAgeMs {
			return
		}
	}
	w.dueAt = &now
	s.scheduleLocked()
}

// ExpectChange announces that a watched change request is about to change. It
// is polled at once and then every active interval, for at most one idle
// interval.
func (s *ForgeService) ExpectChange(ref ChangeRequestRef) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.watches[ChangeRequestKeyOf(ref)]
	if !ok {
		return
	}
	now := s.clock.Now()
	until := now + s.config.IdleIntervalMs
	w.expectingUntil = &until
	w.dueAt = &now
	s.scheduleLocked()
}

// Latest reads the latest snapshot poll result of a watched change request.
func (s *ForgeService) Latest(ref ChangeRequestRef) *ChangeRequestUpdate {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.watches[ChangeRequestKeyOf(ref)]
	if !ok {
		return nil
	}
	return w.latest
}

// watchTiming is what a new watch starts with.
type watchTiming struct {
	dueAt               *int64
	joinAt              *int64
	polledAt            *int64
	unknownMergeability bool
}

// waitOf times the poll after a status.
func waitOf(settledAt, delay int64, polls bool) watchTiming {
	if !polls {
		return watchTiming{}
	}
	due := settledAt + delay
	join := settledAt + delay/2
	return watchTiming{dueAt: &due, joinAt: &join}
}

// openLocked returns the watch of a change request, creating it with `timing`
// when it has none.
func (s *ForgeService) openLocked(ref ChangeRequestRef, timing watchTiming) *watch {
	key := ChangeRequestKeyOf(ref)
	if w, ok := s.watches[key]; ok {
		return w
	}
	w := &watch{
		key: key, ref: ref, reading: -1,
		dueAt: timing.dueAt, joinAt: timing.joinAt, polledAt: timing.polledAt,
		unknownMergeability: timing.unknownMergeability,
	}
	s.watches[key] = w
	s.keys = append(s.keys, key)
	return w
}

// closeLocked stops polling a change request once its last watcher left.
func (s *ForgeService) closeLocked(w *watch) {
	if len(w.listeners) > 0 || len(w.briefListeners) > 0 {
		return
	}
	delete(s.watches, w.key)
	for index, key := range s.keys {
		if key == w.key {
			s.keys = append(s.keys[:index:index], s.keys[index+1:]...)
			break
		}
	}
	s.scheduleLocked()
}

// watchedLocked lists the watches `admit` selects, in creation order.
func (s *ForgeService) watchedLocked(selectWatch func(*watch) bool) []*watch {
	selected := []*watch{}
	for _, key := range s.keys {
		if w, ok := s.watches[key]; ok && selectWatch(w) {
			selected = append(selected, w)
		}
	}
	return selected
}

// staleRead polls a watched change request at once after the first `stale` read
// or write at `headSha`; later ones wait for the regular poll.
func (s *ForgeService) staleRead(ref ChangeRequestRef, headSha string, code FailureCode) {
	if code != FailureStale {
		return
	}
	s.mu.Lock()
	w, ok := s.watches[ChangeRequestKeyOf(ref)]
	if !ok || (w.staleHead != nil && *w.staleHead == headSha) {
		s.mu.Unlock()
		return
	}
	w.staleHead = &headSha
	s.mu.Unlock()
	s.Refresh(ref, nil)
}

// act runs one optional provider action, then polls the change request at once
// when it is watched and the provider has the action.
func (s *ForgeService) act(ref ChangeRequestRef, signal context.Context, missing string,
	pick func(Provider) (func(context.Context) (*ForgeActionFailure, error), bool)) (*ForgeActionFailure, error) {
	registration, err := s.registration(ref.Repository.Forge)
	if err != nil {
		return nil, err
	}
	action, present := pick(registration.provider)
	if !present {
		// Null stands for a provider without the action, which the host was
		// never asked about.
		return &ForgeActionFailure{Code: ActionFailed, Message: "This provider " + missing}, nil
	}
	failure, err := invoke(s, registration, signal, func(op context.Context) (*ForgeActionFailure, error) {
		return action(op)
	})
	if err != nil {
		return nil, err
	}
	s.Refresh(ref, nil)
	return failure, nil
}

// registration reads one forge's provider registration.
func (s *ForgeService) registration(forgeName string) (*registration, error) {
	s.mu.Lock()
	registration, ok := s.providers[forgeName]
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("forge: %s", s.missing(forgeName).Message)
	}
	return registration, nil
}

// providersInOrder snapshots the providers in registration order.
func (s *ForgeService) providersInOrder() []Provider {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.providersInOrderLocked()
}

func (s *ForgeService) providersInOrderLocked() []Provider {
	providers := make([]Provider, 0, len(s.order))
	for _, name := range s.order {
		if registration, ok := s.providers[name]; ok {
			providers = append(providers, registration.provider)
		}
	}
	return providers
}

// missing is the failure of a forge without a provider.
func (s *ForgeService) missing(forgeName string) *ForgeFailure {
	return &ForgeFailure{Code: FailureUnavailable, Message: fmt.Sprintf(`no provider is registered for %q`, forgeName)}
}

// providersChanged announces a provider registration, replacement, or
// withdrawal.
func (s *ForgeService) providersChanged(forgeName string) {
	s.announce("provider change", func(signal context.Context) {
		s.ctx.ParallelAsyncContext(signal, EventProvidersChanged, forgeName)
	})
}

// reviewChanged announces a review change the host accepted.
func (s *ForgeService) reviewChanged(ref ChangeRequestRef, change ForgeReviewChange) {
	s.announce("review change", func(signal context.Context) {
		s.ctx.ParallelAsyncContext(signal, EventReviewChanged, ref, change)
	})
}

// announce starts one parallel dispatch unless the service stopped, keeping it
// among the work disposal waits for and logging listener failures.
func (s *ForgeService) announce(what string, dispatch func(signal context.Context)) {
	if s.lifetime.Err() != nil {
		return
	}
	if !s.pending.add() {
		return
	}
	// Dispatches run one after another in announcement order, as DSH's
	// synchronous listener dispatch does.
	s.chainMu.Lock()
	previous := s.chainTail
	done := make(chan struct{})
	s.chainTail = done
	s.chainMu.Unlock()
	go func() {
		defer s.pending.done()
		defer close(done)
		if previous != nil {
			<-previous
		}
		defer func() {
			if recovered := recover(); recovered != nil {
				s.ctx.Logger().Warn(fmt.Sprintf("forge: %s listener failed: %v", what, recovered), nil)
			}
		}()
		dispatch(s.lifetime)
	}()
}

// scheduleLocked re-arms the single polling timer.
func (s *ForgeService) scheduleLocked() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.disposed {
		return
	}
	var next *int64
	for _, key := range s.keys {
		w, ok := s.watches[key]
		if !ok || w.dueAt == nil {
			continue
		}
		if s.fetching[laneOf(w.ref.Repository.Forge, levelOf(w))] {
			continue
		}
		if next == nil || *w.dueAt < *next {
			next = w.dueAt
		}
	}
	if next == nil {
		return
	}
	delay := *next - s.clock.Now()
	if delay < 0 {
		delay = 0
	}
	s.timer = s.clock.AfterFunc(stdtime.Duration(delay)*stdtime.Millisecond, s.tick)
}

// tick runs one polling round.
func (s *ForgeService) tick() {
	s.mu.Lock()
	s.timer = nil
	s.pollLocked()
	s.mu.Unlock()
}

// laneBatch is the watches of one lane collected by one polling round.
type laneBatch struct {
	forge string
	level statusLevel
	batch []*watch
	due   bool
}

// pollLocked starts one fetch for every lane that has a due change request.
func (s *ForgeService) pollLocked() {
	now := s.clock.Now()
	lanes := []*laneBatch{}
	index := map[string]*laneBatch{}
	for _, key := range s.keys {
		w, ok := s.watches[key]
		if !ok || w.dueAt == nil {
			continue
		}
		forgeName := w.ref.Repository.Forge
		level := levelOf(w)
		lane := laneOf(forgeName, level)
		if s.fetching[lane] {
			continue
		}
		due := *w.dueAt <= now
		if !due && (w.joinAt == nil || *w.joinAt > now) {
			continue
		}
		entry, ok := index[lane]
		if !ok {
			entry = &laneBatch{forge: forgeName, level: level}
			index[lane] = entry
			lanes = append(lanes, entry)
		}
		entry.batch = append(entry.batch, w)
		entry.due = entry.due || due
	}
	for _, lane := range lanes {
		// Watches past the midpoint of their wait ride along with a due one;
		// alone they wait.
		if !lane.due {
			continue
		}
		batch := lane.batch
		forgeName, level := lane.forge, lane.level
		if !s.pending.add() {
			continue
		}
		// Mark the lane before the goroutine runs: a zero-delay re-arm of the
		// timer must not start a second fetch of the same lane.
		s.fetching[laneOf(forgeName, level)] = true
		go func() {
			defer s.pending.done()
			s.fetch(forgeName, level, batch)
		}()
	}
	s.scheduleLocked()
}

// reading is the results of one provider read, by what the provider returned.
type reading struct {
	kind    statusLevel
	results map[ChangeRequestKey]*readValue
}

// readValue is one provider result, a value or a failure.
type readValue struct {
	snapshot *ChangeRequestSnapshot
	brief    *ChangeRequestBrief
	failure  *ForgeFailure
}

// outcome is the settled result of one poll, at a known level.
type outcome struct {
	snapshot *ChangeRequestSnapshot
	brief    *ChangeRequestBrief
	failure  *ForgeFailure
	level    statusLevel
}

// fetch reads one forge's batch at one level, in the parts the provider's batch
// size names, one provider call after another. Never panics.
func (s *ForgeService) fetch(forgeName string, level statusLevel, batch []*watch) {
	lane := laneOf(forgeName, level)
	s.mu.Lock()
	s.fetching[lane] = true
	for _, w := range batch {
		w.dueAt = nil
		w.reading = int(level)
	}
	registration := s.providers[forgeName]
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.fetching, lane)
		for _, w := range batch {
			if w.reading == int(level) {
				w.reading = -1
			}
		}
		s.scheduleLocked()
		s.mu.Unlock()
	}()
	var provider Provider
	if registration != nil {
		provider = registration.provider
	}
	for _, part := range partsOf(batch, provider, level) {
		s.mu.Lock()
		claim := s.claimLocked(part, level)
		s.mu.Unlock()
		if len(claim) == 0 {
			continue
		}
		result, callFailure := s.read(forgeName, registration, level, claim)
		s.mu.Lock()
		current := s.providers[forgeName]
		// The results of a withdrawn registration are discarded; its
		// withdrawal settled the watches.
		if s.disposed || current != registration {
			s.mu.Unlock()
			return
		}
		var deliveries []func()
		for _, w := range claim {
			if w.reading == int(level) {
				w.reading = -1
			}
			if s.watches[w.key] != w {
				continue
			}
			refreshAt := w.dueAt
			deliveries = append(deliveries, s.settleLocked(w, outcomeOf(w.key, level, result, callFailure), refreshAt)...)
		}
		s.mu.Unlock()
		for _, deliver := range deliveries {
			deliver()
		}
	}
}

// claimLocked takes the watches of one part that its provider call reads.
func (s *ForgeService) claimLocked(part []*watch, level statusLevel) []*watch {
	startedAt := s.clock.Now()
	claim := []*watch{}
	moved := false
	for _, w := range part {
		if s.watches[w.key] != w || w.reading != int(level) {
			continue
		}
		if levelOf(w) != level {
			w.reading = -1
			if w.dueAt == nil {
				due := startedAt
				w.dueAt = &due
			}
			moved = true
			continue
		}
		// This call answers a refresh that was asked for while the watch
		// waited for it.
		w.dueAt = nil
		polled := startedAt
		w.polledAt = &polled
		claim = append(claim, w)
	}
	if moved {
		s.scheduleLocked()
	}
	return claim
}

// read reads one part of a batch within its own fetch deadline. A call that
// rejects or outlives its deadline is the part's failure.
func (s *ForgeService) read(forgeName string, registration *registration, level statusLevel, part []*watch) (*reading, *ForgeFailure) {
	if registration == nil {
		return nil, s.missing(forgeName)
	}
	deadline, cancel := s.deadline(s.lifetime, s.config.FetchTimeoutMs)
	defer cancel()
	refs := make([]ChangeRequestRef, 0, len(part))
	for _, w := range part {
		refs = append(refs, w.ref)
	}
	if level == levelBrief {
		if fetcher, ok := registration.provider.(BriefFetcher); ok {
			results, err := invoke(s, registration, deadline, func(op context.Context) (map[ChangeRequestKey]Result[ChangeRequestBrief], error) {
				return fetcher.FetchBriefs(op, refs)
			})
			if err != nil {
				return nil, fetchFailure(err, deadline)
			}
			values := map[ChangeRequestKey]*readValue{}
			for key, result := range results {
				values[key] = &readValue{brief: briefOf(result), failure: result.Failure}
			}
			return &reading{kind: levelBrief, results: values}, nil
		}
	}
	results, err := invoke(s, registration, deadline, func(op context.Context) (map[ChangeRequestKey]Result[ChangeRequestSnapshot], error) {
		return registration.provider.Fetch(op, refs)
	})
	if err != nil {
		return nil, fetchFailure(err, deadline)
	}
	values := map[ChangeRequestKey]*readValue{}
	for key, result := range results {
		values[key] = &readValue{snapshot: snapshotOf(result), failure: result.Failure}
	}
	return &reading{kind: levelSnapshot, results: values}, nil
}

// fetchFailure renders one failed provider call as DSH does.
func fetchFailure(err error, signal context.Context) *ForgeFailure {
	if reason := timeout.TimeoutOf(signal, FetchTimeoutCode); reason != nil {
		return &ForgeFailure{Code: FailureUnavailable, Message: reason.Error()}
	}
	return &ForgeFailure{Code: FailureUnavailable, Message: errorMessage(err)}
}

// snapshotOf converts a provider result.
func snapshotOf(result Result[ChangeRequestSnapshot]) *ChangeRequestSnapshot {
	if result.Failure != nil {
		return nil
	}
	return &result.Value
}

func briefOf(result Result[ChangeRequestBrief]) *ChangeRequestBrief {
	if result.Failure != nil {
		return nil
	}
	return &result.Value
}

// outcomeOf is the outcome of one provider read for one of its change requests.
func outcomeOf(key ChangeRequestKey, level statusLevel, read *reading, callFailure *ForgeFailure) outcome {
	missing := outcome{failure: &ForgeFailure{Code: FailureUnavailable, Message: fmt.Sprintf("provider returned no result for %s", key)}, level: level}
	if callFailure != nil {
		return outcome{failure: callFailure, level: level}
	}
	if read == nil {
		return missing
	}
	value, ok := read.results[key]
	if !ok || value == nil {
		return missing
	}
	if value.failure != nil {
		return outcome{failure: value.failure, level: level}
	}
	if read.kind == levelSnapshot {
		if value.snapshot == nil {
			return missing
		}
		return outcome{snapshot: value.snapshot, level: level}
	}
	if value.brief == nil {
		return missing
	}
	return outcome{brief: value.brief, level: level}
}

// settleLocked records one poll result, times the next poll, and returns the
// deliveries to run outside the lock.
func (s *ForgeService) settleLocked(w *watch, result outcome, refreshAt *int64) []func() {
	fetchedAt := s.clock.Now()
	key := w.key
	var update *ChangeRequestUpdate
	var brief *ChangeRequestBriefUpdate
	var wait watchTiming
	if result.failure != nil {
		w.failures++
		value := ChangeRequestBriefUpdate{Key: key, FetchedAt: fetchedAt, Failure: result.failure}
		brief = &value
		if result.level == levelSnapshot {
			snapshotUpdate := ChangeRequestUpdate{Key: key, FetchedAt: fetchedAt, Failure: result.failure}
			update = &snapshotUpdate
		}
		due := fetchedAt + BackoffDelay(w.failures, s.config.PollIntervals)
		wait = watchTiming{dueAt: &due}
	} else {
		w.failures = 0
		if result.snapshot != nil {
			snapshotUpdate := ChangeRequestUpdate{Key: key, FetchedAt: fetchedAt, Snapshot: result.snapshot}
			update = &snapshotUpdate
		}
		var state ChangeRequestBrief
		if result.snapshot != nil {
			state = result.snapshot.Brief()
		} else {
			state = *result.brief
		}
		value := ChangeRequestBriefUpdate{Key: key, FetchedAt: fetchedAt, Brief: &state}
		brief = &value
		delay, polls := NextPollDelay(state, s.config.PollIntervals, w.unknownMergeability)
		if w.expectingUntil != nil {
			// Running checks are the announced change, and nothing follows a
			// closed or merged change request.
			if state.State != StateOpen || state.ChecksRollup == RollupPending || fetchedAt >= *w.expectingUntil {
				w.expectingUntil = nil
			} else {
				delay, polls = s.config.ActiveIntervalMs, true
			}
		}
		wait = waitOf(fetchedAt, delay, polls)
		w.unknownMergeability = state.Mergeability == Unknown
	}
	if update != nil {
		w.latest = update
	}
	// A refresh requested after this fetch started needs a subsequent fetch,
	// even for a terminal result.
	if refreshAt != nil {
		w.dueAt = refreshAt
		w.joinAt = nil
	} else {
		w.dueAt = wait.dueAt
		w.joinAt = wait.joinAt
	}
	// A stopped or stopping service notifies nobody: its watchers are being
	// released with the composition.
	if s.disposed || s.ctx.Fiber().State() != cordis.Active {
		return nil
	}
	deliveries := []func(){}
	if update != nil {
		deliveries = append(deliveries, s.deliverSnapshots(w, update)...)
	}
	deliveries = append(deliveries, s.deliverBriefs(w, brief)...)
	return deliveries
}

// deliverSnapshots notifies the snapshot watchers of one result.
func (s *ForgeService) deliverSnapshots(w *watch, update *ChangeRequestUpdate) []func() {
	watchers := append([]snapshotWatcher{}, w.listeners...)
	deliveries := make([]func(), 0, len(watchers))
	for _, entry := range watchers {
		entry := entry
		deliveries = append(deliveries, func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					s.ctx.Logger().Warn(fmt.Sprintf("forge: change request listener failed: %v", recovered), nil)
				}
			}()
			entry.fn(*update)
		})
	}
	return deliveries
}

// deliverBriefs notifies the brief watchers of one result.
func (s *ForgeService) deliverBriefs(w *watch, update *ChangeRequestBriefUpdate) []func() {
	watchers := append([]briefWatcher{}, w.briefListeners...)
	deliveries := make([]func(), 0, len(watchers))
	for _, entry := range watchers {
		entry := entry
		deliveries = append(deliveries, func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					s.ctx.Logger().Warn(fmt.Sprintf("forge: change request listener failed: %v", recovered), nil)
				}
			}()
			entry.fn(*update)
		})
	}
	return deliveries
}

// dispose stops polling and waits for the work in flight.
func (s *ForgeService) dispose() {
	s.mu.Lock()
	if s.disposed {
		s.mu.Unlock()
		return
	}
	s.disposed = true
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.stop(errors.New("forge service disposed"))
	s.mu.Unlock()
	s.pending.closeAndWait()
}

// invoke runs one provider call under the caller's signal, the service's
// lifetime, and the registration's lifetime.
func invoke[T any](s *ForgeService, registration *registration, signal context.Context, action func(op context.Context) (T, error)) (T, error) {
	var zero T
	operation, cancel := fuseContexts(signal, s.lifetime, registration.lifetime)
	defer cancel(nil)
	if err := context.Cause(operation); err != nil {
		return zero, err
	}
	if !registration.pending.add() {
		return zero, context.Cause(registration.lifetime)
	}
	defer registration.pending.done()
	if !s.pending.add() {
		return zero, context.Cause(s.lifetime)
	}
	defer s.pending.done()
	value, err := action(operation)
	if err != nil {
		return zero, err
	}
	if cause := context.Cause(operation); cause != nil {
		return zero, cause
	}
	return value, nil
}

// deadline fuses a signal with this service's fetch timeout. The timer runs on
// the service clock, so the DSH spec's fake timers stay reproducible, while the
// abort reason keeps DSH's code and text (`FORGE_FETCH_TIMEOUT after 500ms`).
func (s *ForgeService) deadline(signal context.Context, ms int64) (context.Context, func()) {
	joined, cancel := fuseContexts(signal)
	timer := s.clock.AfterFunc(stdtime.Duration(ms)*stdtime.Millisecond, func() {
		cancel(timeout.NewTimeoutReason(FetchTimeoutCode, float64(ms)))
	})
	return joined, func() {
		timer.Stop()
		cancel(nil)
	}
}

// fuseContexts is `AbortSignal.any`: cancellation follows the first source
// that fires, with its cause.
func fuseContexts(sources ...context.Context) (context.Context, func(error)) {
	base := context.WithoutCancel(context.Background())
	joined, cancel := context.WithCancelCause(base)
	stops := make([]func() bool, 0, len(sources))
	done := false
	for _, source := range sources {
		if source == nil {
			continue
		}
		if cause := context.Cause(source); cause != nil {
			cancel(cause)
			done = true
			break
		}
		stops = append(stops, context.AfterFunc(source, func() { cancel(context.Cause(source)) }))
	}
	return joined, func(cause error) {
		if !done {
			cancel(cause)
		}
		for _, stop := range stops {
			stop()
		}
	}
}

// partsOf splits one fetch's batch into the parts each provider call reads.
func partsOf(batch []*watch, provider Provider, level statusLevel) [][]*watch {
	size, declared := 0, false
	if provider != nil {
		switch {
		case level == levelBrief && hasBriefFetcher(provider):
			if batcher, ok := provider.(BriefBatcher); ok {
				size, declared = batcher.BriefBatchSize()
			}
		default:
			if batcher, ok := provider.(SnapshotBatcher); ok {
				size, declared = batcher.SnapshotBatchSize()
			}
		}
	}
	if !declared || size <= 0 {
		return [][]*watch{batch}
	}
	hosts := []string{}
	byHost := map[string][]*watch{}
	for _, w := range batch {
		host := lower(w.ref.Repository.Host)
		if _, ok := byHost[host]; !ok {
			hosts = append(hosts, host)
		}
		byHost[host] = append(byHost[host], w)
	}
	parts := [][]*watch{}
	for _, host := range hosts {
		hosted := byHost[host]
		for start := 0; start < len(hosted); start += size {
			end := start + size
			if end > len(hosted) {
				end = len(hosted)
			}
			parts = append(parts, hosted[start:end])
		}
	}
	return parts
}

func hasBriefFetcher(provider Provider) bool {
	_, ok := provider.(BriefFetcher)
	return ok
}

// viewerReads is the viewer reads of one provider, bound to it.
type viewerReadsPair struct {
	list  func(context.Context, ForgeViewerQuery) Result[ForgeViewerList]
	count func(context.Context, string) Result[map[ForgeViewerFilter]int]
}

// viewerReads reads the viewer reads a provider offers on a host.
func viewerReads(provider Provider, host string, filter *ForgeViewerFilter) (viewerReadsPair, *ForgeFailure) {
	lister, ok := provider.(ViewerLister)
	if !ok {
		return viewerReadsPair{}, &ForgeFailure{Code: FailureUnsupported, Message: "This provider does not read viewer lists"}
	}
	capability := lister.ViewerCapability()
	served := false
	for _, name := range capability.Hosts {
		if name == host {
			served = true
			break
		}
	}
	if !served {
		return viewerReadsPair{}, &ForgeFailure{Code: FailureUnsupported, Message: "This provider does not list change requests on " + host}
	}
	if filter != nil && !capability.Has(*filter) {
		return viewerReadsPair{}, &ForgeFailure{Code: FailureUnsupported, Message: "This provider does not read the " + string(*filter) + " list"}
	}
	return viewerReadsPair{list: lister.ListForViewer, count: lister.CountForViewer}, nil
}

// tasks is a wait group that refuses new work once closed.
type tasks struct {
	mu     sync.Mutex
	wg     sync.WaitGroup
	closed bool
	active int
}

// add tracks one task; false once the group closed.
func (t *tasks) add() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.wg.Add(1)
	t.active++
	return true
}

// done settles one task.
func (t *tasks) done() {
	t.mu.Lock()
	t.active--
	t.mu.Unlock()
	t.wg.Done()
}

// running counts the tracked tasks that have not settled.
func (t *tasks) running() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.active
}

// closeAndWait refuses new tasks and waits for the tracked ones.
func (t *tasks) closeAndWait() {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.wg.Wait()
}

// lower lowercases an ASCII host name as `String.prototype.toLowerCase` does
// for the host characters the contract allows.
func lower(value string) string {
	changed := false
	for i := 0; i < len(value); i++ {
		if value[i] >= 'A' && value[i] <= 'Z' {
			changed = true
			break
		}
	}
	if !changed {
		return value
	}
	out := []byte(value)
	for i := range out {
		if out[i] >= 'A' && out[i] <= 'Z' {
			out[i] += 'a' - 'A'
		}
	}
	return string(out)
}

// errorMessage renders an error as `String(error)` does for a Go error.
func errorMessage(err error) string {
	if err == nil {
		return "null"
	}
	return err.Error()
}

// sortedKeys is a deterministic key order for tests and diagnostics.
func sortedKeys[V any](values map[ChangeRequestKey]V) []ChangeRequestKey {
	keys := make([]ChangeRequestKey, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

// default export: ForgeService is the plugin's service.
var _ = cordis.NewServiceKey[*ForgeService]
