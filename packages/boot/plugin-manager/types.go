// Port of DSH packages/boot/plugin-manager/src/types.ts and the wire shapes of
// packages/host/plugin-inventory/src/types.ts it re-uses.
//
// Public plugin management records shared with clients. Field spellings and
// optionality are the ones the published Typert client validates
// (@deepseek-ai/dsh-plugin-manager/lib/typert.remote-client.js).

package pluginmanager

import (
	"encoding/json"
	"strings"

	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// PluginEntryID is the stable Loader-tree identity of one configured entry.
type PluginEntryID = string

// ReadOnlyReason tells why a plugin row cannot be changed through the profile
// patch (DSH ReadOnlyReason).
type ReadOnlyReason = string

const (
	// ReadOnlyManagementRequired marks a row plugin management itself needs.
	ReadOnlyManagementRequired ReadOnlyReason = "management-required"
	// ReadOnlyUnaddressable marks a row without a unique profile patch target.
	ReadOnlyUnaddressable ReadOnlyReason = "unaddressable"
)

// Meta is PluginLocalizedMeta: local display text, an icon data URL, or a
// metadata diagnostic. Title and Description are optional on the wire: DSH
// omits each when the package declared none, so consumers keep their
// technical-name fallback.
type Meta struct {
	Title       *pm.LocalizedText `json:"title,omitempty"`
	Description *pm.LocalizedText `json:"description,omitempty"`
	Icon        string            `json:"icon,omitempty"`
	// Error is the unmodified local metadata diagnostic.
	Error string `json:"error,omitempty"`
}

// TitleText is the display title, empty when the package declared none.
func (m *Meta) TitleText() pm.LocalizedText {
	if m == nil || m.Title == nil {
		return pm.LocalizedText{}
	}
	return *m.Title
}

// DescriptionText is the display introduction, empty when none was declared.
func (m *Meta) DescriptionText() pm.LocalizedText {
	if m == nil || m.Description == nil {
		return pm.LocalizedText{}
	}
	return *m.Description
}

// PluginInfo is one running-profile entry and its persistent control
// availability (PluginInfo = PluginInventoryEntry + patchId | readOnlyReason).
type PluginInfo struct {
	EntryID    PluginEntryID `json:"entryId"`
	ModuleName string        `json:"moduleName"`
	Meta       *Meta         `json:"meta,omitempty"`
	// Enabled is the effective Loader enablement, including disabled ancestors.
	Enabled bool `json:"enabled"`
	// FiberPhase is the root Fiber's state, null when there is none.
	FiberPhase *string `json:"fiberPhase"`
	// Diagnostic is the startup failure message of a failed fiber.
	Diagnostic string `json:"diagnostic,omitempty"`
	// PatchID is the profile patch target; ReadOnlyReason replaces it.
	PatchID        *string         `json:"patchId,omitempty"`
	ReadOnlyReason *ReadOnlyReason `json:"readOnlyReason,omitempty"`
}

// BundleRowInfo is one row a bundle's patch declares.
type BundleRowInfo struct {
	RowID      string `json:"rowId"`
	ModuleName string `json:"moduleName"`
	Meta       *Meta  `json:"meta,omitempty"`
	// EntryID is the Loader entry carrying this row, when exactly one has its id.
	EntryID *string `json:"entryId,omitempty"`
}

// InstallTarget is the exact spec an on-demand catalog entry is installed from.
type InstallTarget struct {
	Spec    string `json:"spec"`
	Version string `json:"version"`
}

// BundleInfo is one shipped, profile-installed, or discoverable bundle.
type BundleInfo struct {
	Name string `json:"name"`
	// Official: project-maintained optional bundle or on-demand catalog entry.
	Official bool `json:"official"`
	// Availability is the readable package location.
	Availability  string         `json:"availability"`
	InstallTarget *InstallTarget `json:"installTarget,omitempty"`
	Version       string         `json:"version,omitempty"`
	Meta          *Meta          `json:"meta,omitempty"`
	// Description is the untranslated manifest description.
	Description     string `json:"description,omitempty"`
	ListedByDefault *bool  `json:"listedByDefault,omitempty"`
	// Enabled: selected in the profile manifest.
	Enabled bool `json:"enabled"`
	// Installed: the profile declares this dependency.
	Installed bool `json:"installed"`
	// Source is the spec an installation would install this dependency from.
	Source string `json:"source,omitempty"`
	// Optional: the installation ships the bundle for the person to switch on.
	Optional bool `json:"optional"`
	// Removable is whether the profile may drop the row or its dependency.
	Removable bool `json:"removable"`
	// Update is absent: this build never replaces an installed bundle.
	Update         string           `json:"update,omitempty"`
	ReadOnlyReason *ReadOnlyReason  `json:"readOnlyReason,omitempty"`
	Error          *ManagementError `json:"error,omitempty"`
	// Rows are the rows the bundle's patch inserts, in declaration order.
	Rows []BundleRowInfo `json:"rows"`
	// Overrides are the ids of rows the bundle's patch changes without declaring them.
	Overrides []string `json:"overrides"`
}

// IncompatiblePlugin is a package whose declared DSH requirements reject the
// running DSH version, without an exemption for the exact pair.
type IncompatiblePlugin struct {
	Name           string            `json:"name"`
	Version        string            `json:"version"`
	RuntimeVersion string            `json:"runtimeVersion"`
	Requirements   map[string]string `json:"requirements"`
}

// ManagementError is a localizable management failure and an optional
// external diagnostic.
type ManagementError struct {
	Code       string `json:"code"`
	Diagnostic string `json:"diagnostic,omitempty"`
	// Incompatible is present with `incompatible-version`.
	Incompatible []IncompatiblePlugin `json:"incompatible,omitempty"`
	// Platforms is present with `unsupported-platform`.
	Platforms []string `json:"platforms,omitempty"`
}

// Management failure codes (DSH ManagementError['code']).
const (
	CodeManagementRequired  = "management-required"
	CodeUnaddressable       = "unaddressable"
	CodeUnknownPlugin       = "unknown-plugin"
	CodeInvalidSpec         = "invalid-spec"
	CodeAlreadyInstalled    = "already-installed"
	CodeAmbiguousInstall    = "ambiguous-install"
	CodeNotBundle           = "not-bundle"
	CodeNotRemovable        = "not-removable"
	CodeStopProfile         = "stop-profile"
	CodeBundleInUse         = "bundle-in-use"
	CodeStaleApproval       = "stale-approval"
	CodeIncompatible        = "incompatible-version"
	CodeUnsupportedPlatform = "unsupported-platform"
	CodeUnexpectedPackage   = "unexpected-package"
	CodeOperationError      = "operation-error"
)

// PackageResult is DSH `PackageResult`: one package operation run's outcome,
// including the retrieval path for its unabridged diagnostics.
type PackageResult struct {
	// ExitCode is the status the run is read as having ended with; a run the
	// manager terminated records the coerced status 1.
	ExitCode  int    `json:"exitCode"`
	Output    string `json:"output"`
	Truncated bool   `json:"truncated"`
	LogPath   string `json:"logPath"`
	// Kind is present when the run failed: what kind of failure its exit and
	// output describe.
	Kind string `json:"kind,omitempty"`
	// TimedOut is a run the manager terminated at its silence bound (or a
	// GitHub connection check that hit its deadline), so ExitCode records the
	// status its failure is read as rather than a status the process returned.
	TimedOut bool `json:"timedOut,omitempty"`
	// Incompatible is present when a compatibility check refused the run.
	Incompatible []IncompatiblePlugin `json:"incompatible,omitempty"`
	// Unmet is present when an `expected` check refused the run.
	Unmet string `json:"unmet,omitempty"`
}

// Package operation failure kinds (DSH PluginInstallFailureKind), the `unmet`
// refusals and the `failedAt` attributions. None is reachable in this build —
// no package operation runs — but the vocabulary stays declared, as the
// restart reasons do (tools.go `restartSteps`).
const (
	FailurePnpmMissing     = "pnpm-missing"
	FailureTimeout         = "timeout"
	FailureNotFound        = "not-found"
	FailureNoMatchingVer   = "no-matching-version"
	FailureNetwork         = "network"
	FailureDiskFull        = "disk-full"
	FailurePermission      = "permission"
	FailureBuildBlocked    = "build-blocked"
	FailureIntegrity       = "integrity"
	FailureUnknown         = "unknown"
	UnmetUnexpectedPackage = "unexpected-package"
	UnmetNotBundle         = "not-bundle"
	FailedAtRegistry       = "registry"
	FailedAtSpecHost       = "spec-host"
)

// ChangeResult is one persisted change and its independently observed
// application outcome. Field order is the description's
// (`lib/typert.remote-client.js` `pluginManager/*` result schemas).
type ChangeResult struct {
	Changed bool `json:"changed"`
	// Application is one of the five outcomes the client validates.
	Application string `json:"application"`
	// RestartReason is present with `restart-required`.
	RestartReason string           `json:"restartReason,omitempty"`
	Stage         string           `json:"stage"`
	Target        string           `json:"target"`
	Enabled       *bool            `json:"enabled,omitempty"`
	Error         *ManagementError `json:"error,omitempty"`
	// Warnings are pre-existing inactive entries the operation left as they were.
	Warnings []string `json:"warnings,omitempty"`
	// PackageResult is the last package operation run's outcome. This build
	// runs no package manager, so it stays absent (PARITY → 未移植).
	PackageResult *PackageResult `json:"packageResult,omitempty"`
	// Bundle is the bundle an installation added.
	Bundle string `json:"bundle,omitempty"`
	// Version is the installed bundle's manifest version, when declared.
	Version string `json:"version,omitempty"`
	// PendingBuilds are exact `allowBuilds` keys awaiting explicit script
	// approval in the profile's pnpm settings.
	PendingBuilds []string `json:"pendingBuilds,omitempty"`
	// ApprovedBuilds are package script permissions saved before the attempt.
	ApprovedBuilds []string `json:"approvedBuilds,omitempty"`
	// Registries are the registries the installation asked, in order; a null
	// entry is a publisher-defined default registry (DSH `Registry` is
	// `string | null`).
	Registries []*string `json:"registries,omitempty"`
	// FailedAt names what the last failed run could not reach.
	FailedAt string `json:"failedAt,omitempty"`
}

// Application outcomes (DSH ChangeResult['application']).
const (
	ApplicationApplied         = "applied"
	ApplicationRestartRequired = "restart-required"
	ApplicationOverridden      = "overridden"
	ApplicationFailed          = "failed"
	ApplicationCancelled       = "cancelled"
)

// Stages (DSH ChangeResult['stage']).
const (
	StageInstall = "install"
	StageEnable  = "enable"
	StageRemove  = "remove"
)

// RestartReasonNoHMR is the only restart reason this build reports: it runs
// without the HMR service, so every saved change takes effect at the next start.
const RestartReasonNoHMR = "no-hmr"

// PluginRegistries is the registries the manager is configured to ask.
type PluginRegistries struct {
	Registry           *string  `json:"registry"`
	FallbackRegistries []string `json:"fallbackRegistries"`
	// Resolved is what pnpm's own configuration names; always null here
	// because this build never runs pnpm.
	Resolved *string `json:"resolved"`
}

// VersionExemptions is the profile's own compatibility file, as read.
type VersionExemptions struct {
	Exemptions map[string][]string `json:"exemptions"`
	Warnings   []string            `json:"warnings"`
}

// Inspection outcomes (DSH PluginSpecInspection).
const (
	InspectionAccepted = "accepted"
	InspectionRefused  = "refused"
)

// Refusal problems (DSH PluginSpecInspection problem codes).
const (
	ProblemUnknown      = "unknown"
	ProblemNetwork      = "network"
	ProblemNotFound     = "not-found"
	ProblemInvalidSpec  = "invalid-spec"
	ProblemInstalled    = "already-installed"
	ProblemNotPackage   = "not-a-package"
	ProblemNotBundle    = "not-a-bundle"
	ProblemNotUpdatable = "not-updatable"
)

// PluginSpecInspection is what a spec names before installing it.
type PluginSpecInspection struct {
	Status string `json:"status"`
	// Accepted fields.
	Kind        string  `json:"kind,omitempty"`
	Bundle      *bool   `json:"bundle,omitempty"`
	Registry    *string `json:"registry,omitempty"`
	Host        string  `json:"host,omitempty"`
	Name        string  `json:"name,omitempty"`
	Version     string  `json:"version,omitempty"`
	Description string  `json:"description,omitempty"`
	// Refused fields.
	Problem    string    `json:"problem,omitempty"`
	Reason     string    `json:"reason,omitempty"`
	Registries []*string `json:"registries,omitempty"`
}

// MarshalJSON writes DSH's wire shape: the accepted record always carries
// `bundle` (null when the spec's form does not say) and `registry` (null for a
// deployment without a configured registry), in DSH's order; the refused
// record carries only problem, reason, and the registries asked.
func (i PluginSpecInspection) MarshalJSON() ([]byte, error) {
	var builder strings.Builder
	builder.WriteByte('{')
	field := func(name string, value any, first bool) error {
		if !first {
			builder.WriteByte(',')
		}
		encoded, err := json.Marshal(name)
		if err != nil {
			return err
		}
		builder.Write(encoded)
		builder.WriteByte(':')
		encoded, err = json.Marshal(value)
		if err != nil {
			return err
		}
		builder.Write(encoded)
		return nil
	}
	if err := field("status", i.Status, true); err != nil {
		return nil, err
	}
	if i.Status == InspectionAccepted {
		if err := field("kind", i.Kind, false); err != nil {
			return nil, err
		}
		var bundle any
		if i.Bundle != nil {
			bundle = *i.Bundle
		}
		if err := field("bundle", bundle, false); err != nil {
			return nil, err
		}
		var registry any
		if i.Registry != nil {
			registry = *i.Registry
		}
		if err := field("registry", registry, false); err != nil {
			return nil, err
		}
		for _, optional := range []struct{ name, value string }{
			{"name", i.Name}, {"version", i.Version}, {"description", i.Description}, {"host", i.Host},
		} {
			if optional.value == "" {
				continue
			}
			if err := field(optional.name, optional.value, false); err != nil {
				return nil, err
			}
		}
	} else {
		if err := field("problem", i.Problem, false); err != nil {
			return nil, err
		}
		if err := field("reason", i.Reason, false); err != nil {
			return nil, err
		}
		if i.Registries != nil {
			if err := field("registries", i.Registries, false); err != nil {
				return nil, err
			}
		}
	}
	builder.WriteByte('}')
	return []byte(builder.String()), nil
}

// PluginInstallCancellation is the answer to `cancelInstall`.
type PluginInstallCancellation struct {
	Status string `json:"status"`
}

// Cancellation statuses (DSH PluginInstallCancellation['status']).
const (
	CancellationNotRunning = "not-running"
	CancellationCancelled  = "cancelled"
	CancellationTooLate    = "too-late"
)

// RegistryAttempt is one registry a lookup asked.
type RegistryAttempt struct {
	Registry *string `json:"registry"`
	Problem  string  `json:"problem,omitempty"`
	Reason   string  `json:"reason,omitempty"`
}

// PluginVersion is one published version newer than the installed one.
type PluginVersion struct {
	Version      string              `json:"version"`
	PublishedAt  string              `json:"publishedAt,omitempty"`
	Tags         []string            `json:"tags"`
	Prerelease   bool                `json:"prerelease"`
	Deprecated   string              `json:"deprecated,omitempty"`
	Bundle       bool                `json:"bundle"`
	Incompatible *IncompatiblePlugin `json:"incompatible,omitempty"`
}

// PluginVersionList is what `listVersions` answered.
type PluginVersionList struct {
	Status    string            `json:"status"`
	Installed string            `json:"installed,omitempty"`
	Registry  *string           `json:"registry,omitempty"`
	Attempts  []RegistryAttempt `json:"attempts"`
	Versions  []PluginVersion   `json:"versions,omitempty"`
	Omitted   *int              `json:"omitted,omitempty"`
	Problem   string            `json:"problem,omitempty"`
	Reason    string            `json:"reason,omitempty"`
}

// BundleDetail is a bundle's long description.
type BundleDetail struct {
	Status   string `json:"status"`
	Origin   string `json:"origin,omitempty"`
	Path     string `json:"path,omitempty"`
	Markdown string `json:"markdown,omitempty"`
}

// PluginUpdateStep is one announced update step.
type PluginUpdateStep = string

// PluginUpdateResult is what `updateBundle` answered.
type PluginUpdateResult struct {
	From    string           `json:"from"`
	To      string           `json:"to"`
	Step    PluginUpdateStep `json:"step"`
	Result  ChangeResult     `json:"result"`
	Restore *ChangeResult    `json:"restore,omitempty"`
}

// PluginOperation is one diagnostic event about a management operation
// (DSH plugin-manager/diagnostic.ts PluginOperation).
type PluginOperation struct {
	ID            string  `json:"id"`
	Time          string  `json:"time"`
	Reason        string  `json:"reason"`
	Target        *string `json:"target"`
	Stage         string  `json:"stage"`
	Enabled       *bool   `json:"enabled,omitempty"`
	Version       string  `json:"version,omitempty"`
	Phase         string  `json:"phase"`
	Application   string  `json:"application,omitempty"`
	Changed       *bool   `json:"changed,omitempty"`
	ErrorCode     string  `json:"errorCode,omitempty"`
	RestartReason string  `json:"restartReason,omitempty"`
}
