// Port of DSH packages/subprocess/subprocess-local/src/linux-scope-selector.ts.
//
// Linux native containment decisions over injected host observations. The
// selector is provider-lifetime state: it probes on the first selection and
// again only after a scope launch never started its target, a different user
// manager listener appears under a negative verdict, or the systemd-run binary
// changes under a positive one. A positive verdict confirms the user manager on
// every selection. Selection is synchronous, so a decision stays valid for the
// launch that follows it.

package subprocesslocal

import "sync"

// LiteralArgvOptions are the systemd-run options that keep target argv
// literal; empty where scope mode never expands argv.
type LiteralArgvOptions []string

// LinuxScopeObservations are the host checks consulted by each selection; the
// runtime supplies the real ones and tests script them.
type LinuxScopeObservations struct {
	// Probe runs the deep transient-scope probe: literal-argv options when a
	// scope can start, otherwise ok false.
	Probe func() (literalArgv LiteralArgvOptions, ok bool)
	// ManagerListener identifies the process listening on the user manager's
	// private socket.
	ManagerListener func() (inode string, ok bool)
	// ConfirmManager confirms the user manager before a launch under a
	// positive verdict.
	ConfirmManager func() bool
	// LauncherIdentity identifies the systemd-run binary scope launches
	// resolve.
	LauncherIdentity func() (identity string, ok bool)
}

// LinuxProbeTrigger is the event that made the selector probe: the first
// selection or one that invalidated the previous verdict.
type LinuxProbeTrigger string

const (
	// LinuxProbeFirst is the provider's first selection.
	LinuxProbeFirst LinuxProbeTrigger = "first"
	// LinuxProbeScopeNotStarted is a scope launch that exited before its bootstrap started the target.
	LinuxProbeScopeNotStarted LinuxProbeTrigger = "scope-not-started"
	// LinuxProbeNewListener is a new user-manager listener under a negative verdict.
	LinuxProbeNewListener LinuxProbeTrigger = "new-listener"
	// LinuxProbeLauncherChanged is a replaced systemd-run binary under a positive verdict.
	LinuxProbeLauncherChanged LinuxProbeTrigger = "launcher-changed"
)

// Linux scope decision kinds.
const (
	// LinuxScopeKindScope is the transient user-scope launch.
	LinuxScopeKindScope = "scope"
	// LinuxScopeKindFallback is the detached process-group fallback.
	LinuxScopeKindFallback = "fallback"
)

// Linux scope decision reasons.
const (
	// LinuxReasonProbeAvailable: a probe found scope support.
	LinuxReasonProbeAvailable = "probe-available"
	// LinuxReasonManagerConfirmed: a positive verdict confirmed the user manager.
	LinuxReasonManagerConfirmed = "manager-confirmed"
	// LinuxReasonProbeUnavailable: a probe found no scope support.
	LinuxReasonProbeUnavailable = "probe-unavailable"
	// LinuxReasonManagerUnconfirmed: a positive verdict could not confirm the manager for this launch.
	LinuxReasonManagerUnconfirmed = "manager-unconfirmed"
	// LinuxReasonNoListener: a negative verdict saw no listener.
	LinuxReasonNoListener = "no-listener"
	// LinuxReasonSameListener: a negative verdict saw the listener present at the failed probe.
	LinuxReasonSameListener = "same-listener"
)

// LinuxScopeDecision is one containment decision and the branch that produced it.
type LinuxScopeDecision struct {
	// Kind is LinuxScopeKindScope or LinuxScopeKindFallback.
	Kind string
	// Reason is the decision branch (see the LinuxReason constants).
	Reason string
	// LiteralArgv is the probing branch's literal-argv options (scope only).
	LiteralArgv LiteralArgvOptions
	// Generation is the probe count when the verdict was made; pass it to
	// ScopeNotStarted after a failed launch.
	Generation int
	// Probe is the trigger that produced the verdict ("" for a cached one).
	Probe LinuxProbeTrigger
}

type linuxScopeStateKind int

const (
	linuxScopeUnprobed linuxScopeStateKind = iota
	linuxScopeAvailable
	linuxScopeUnavailable
)

type linuxScopeState struct {
	kind        linuxScopeStateKind
	trigger     LinuxProbeTrigger
	literalArgv LiteralArgvOptions
	launcher    string
	launcherOK  bool
	listener    string
	listenerOK  bool
}

// LinuxScopeSelector is provider-lifetime Linux scope selection.
type LinuxScopeSelector struct {
	observe LinuxScopeObservations

	mu         sync.Mutex
	state      linuxScopeState
	generation int
}

// NewLinuxScopeSelector builds a selector over the given observations.
func NewLinuxScopeSelector(observe LinuxScopeObservations) *LinuxScopeSelector {
	return &LinuxScopeSelector{observe: observe, state: linuxScopeState{kind: linuxScopeUnprobed, trigger: LinuxProbeFirst}}
}

// Select chooses containment for one eligible launch.
func (s *LinuxScopeSelector) Select() LinuxScopeDecision {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.state.kind {
	case linuxScopeUnprobed:
		return s.probe(s.state.trigger)
	case linuxScopeAvailable:
		if identity, ok := observeIdentity(s.observe.LauncherIdentity); identity != s.state.launcher || ok != s.state.launcherOK {
			return s.probe(LinuxProbeLauncherChanged)
		}
		if confirm(s.observe.ConfirmManager) {
			return LinuxScopeDecision{
				Kind:        LinuxScopeKindScope,
				Reason:      LinuxReasonManagerConfirmed,
				LiteralArgv: s.state.literalArgv,
				Generation:  s.generation,
			}
		}
		return LinuxScopeDecision{Kind: LinuxScopeKindFallback, Reason: LinuxReasonManagerUnconfirmed}
	}
	listener, ok := observeIdentity(s.observe.ManagerListener)
	if !ok {
		return LinuxScopeDecision{Kind: LinuxScopeKindFallback, Reason: LinuxReasonNoListener}
	}
	if listener == s.state.listener && ok == s.state.listenerOK {
		return LinuxScopeDecision{Kind: LinuxScopeKindFallback, Reason: LinuxReasonSameListener}
	}
	return s.probe(LinuxProbeNewListener)
}

// ScopeNotStarted records that a scope launched under generation exited before
// its bootstrap started the target, so the next selection probes again.
// Launches from a superseded probe are ignored.
func (s *LinuxScopeSelector) ScopeNotStarted(generation int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if generation == s.generation {
		s.state = linuxScopeState{kind: linuxScopeUnprobed, trigger: LinuxProbeScopeNotStarted}
	}
}

// probe re-observes every host fact behind one verdict.
func (s *LinuxScopeSelector) probe(trigger LinuxProbeTrigger) LinuxScopeDecision {
	s.generation++
	// Read before probing: a manager that starts during a failed probe then
	// counts as a new listener.
	listener, listenerOK := observeIdentity(s.observe.ManagerListener)
	launcher, launcherOK := observeIdentity(s.observe.LauncherIdentity)
	literalArgv, available := probeScope(s.observe.Probe)
	if !available {
		s.state = linuxScopeState{
			kind:       linuxScopeUnavailable,
			listener:   listener,
			listenerOK: listenerOK,
		}
		return LinuxScopeDecision{Kind: LinuxScopeKindFallback, Reason: LinuxReasonProbeUnavailable, Probe: trigger}
	}
	s.state = linuxScopeState{
		kind:        linuxScopeAvailable,
		literalArgv: literalArgv,
		launcher:    launcher,
		launcherOK:  launcherOK,
	}
	return LinuxScopeDecision{
		Kind:        LinuxScopeKindScope,
		Reason:      LinuxReasonProbeAvailable,
		LiteralArgv: literalArgv,
		Generation:  s.generation,
		Probe:       trigger,
	}
}

// observeIdentity calls an optional observation; a missing seam observes nothing.
func observeIdentity(observation func() (string, bool)) (string, bool) {
	if observation == nil {
		return "", false
	}
	return observation()
}

// confirm calls an optional confirmation; a missing seam confirms nothing.
func confirm(observation func() bool) bool {
	if observation == nil {
		return false
	}
	return observation()
}

// probeScope calls an optional deep probe; a missing seam finds no scope.
func probeScope(observation func() (LiteralArgvOptions, bool)) (LiteralArgvOptions, bool) {
	if observation == nil {
		return nil, false
	}
	return observation()
}
