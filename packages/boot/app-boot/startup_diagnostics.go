// Port of DSH packages/boot/app-boot/src/startup-diagnostics.ts.
//
// Configuration-free snapshots captured before a failed startup disposes its
// plugins.

package appboot

import (
	"sort"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// StartupPluginState is one configured entry at the time startup failed.
type StartupPluginState struct {
	ID     string
	Module string
	// Version is "unknown": the Go build has no plugin package metadata service.
	Version string
	// State is disabled, active, pending, failed, disposed, loading,
	// unloading, or (Go-only) unresolved.
	State string
	// Source is the owning tree's base URL.
	Source  string
	Missing []string
}

// StartupServiceState is one service missing from a consumer.
type StartupServiceState struct {
	Consumer string
	Service  string
	// Providers is always empty: the Go kernel exposes no service registry
	// reflection (PARITY.md).
	Providers []string
}

// StartupCompositionDiagnostic is the bounded startup state without plugin
// config or service values.
type StartupCompositionDiagnostic struct {
	Plugins         []StartupPluginState
	Services        []StartupServiceState
	OmittedPlugins  int
	OmittedServices int
}

// CaptureStartupComposition captures Loader state before teardown: at most
// 256 plugin rows and 256 missing-service observations.
func CaptureStartupComposition(l *loader.Loader, lookup func(string) (registry.Factory, bool)) *StartupCompositionDiagnostic {
	auditor := &Auditor{Loader: l, Lookup: lookup}
	var rows []StartupPluginState
	for _, entry := range l.Entries() {
		state := "failed"
		var missing []string
		fiber := entry.Fiber()
		switch {
		case entry.Disabled():
			state = "disabled"
		case entry.Unresolved():
			state = "unresolved"
		case fiber != nil:
			state = fiber.State().String()
			if fiber.State() == cordis.Pending {
				missing = auditor.missingServices(entry, fiber)
			}
		}
		source := "unknown"
		if parent := entry.Parent(); parent != nil && parent.Tree != nil {
			source = parent.Tree.BaseURL()
		} else if base := l.BaseURL(); base != "" {
			source = base
		}
		rows = append(rows, StartupPluginState{ID: entry.ID(), Module: entry.Name(), Version: "unknown", State: state, Source: source, Missing: missing})
	}
	// Inactive rows precede healthy rows so bounded reports retain the failure context.
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].State != "active" && rows[j].State == "active" })
	out := &StartupCompositionDiagnostic{}
	for _, row := range rows {
		for _, service := range row.Missing {
			if len(out.Services) == 256 {
				out.OmittedServices++
				continue
			}
			out.Services = append(out.Services, StartupServiceState{Consumer: row.ID, Service: service, Providers: []string{}})
		}
	}
	if len(rows) > 256 {
		out.OmittedPlugins = len(rows) - 256
		rows = rows[:256]
	}
	out.Plugins = rows
	return out
}
