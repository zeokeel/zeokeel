// Port of DSH apps/desktop-host/src/operation-diagnostics.ts.
//
// Bounded delivery of management facts to the shell which owns durable
// diagnostics. Deliveries are bounded by a budget: events beyond it are
// counted and omitted, and a transport failure never changes the management
// operation it was describing.

package desktophost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	pluginmanager "github.com/zeokeel/zeokeel/packages/boot/plugin-manager"
)

// eventOperation is the plugin-manager management diagnostic event
// (`plugin-manager/operation`, emitted with ParallelAsync).
const eventOperation = "plugin-manager/operation"

// PluginOperationRecord is one diagnostic event; omissions and unknown
// outcomes must not be interpreted as successful operations (DSH
// `PluginOperationRecord`).
type PluginOperationRecord struct {
	// RunID identifies the Host lifetime which observed the operation.
	RunID string `json:"runId"`
	// Operation is the whitelisted management operation.
	Operation pluginmanager.PluginOperation `json:"operation"`
	// TransportDropped counts deliveries omitted before this one.
	TransportDropped int `json:"transportDropped"`
}

var (
	uuidPattern    = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	isoTimePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$`)
	// operationReason, operationStage, operationPhase, applicationKind,
	// managementError, and restartReason are the DSH zod whitelists.
	operationReason = map[string]bool{"plugin": true, "bundle": true, "install": true, "remove": true}
	operationStage  = map[string]bool{"install": true, "enable": true, "remove": true}
	operationPhase  = map[string]bool{"started": true, "unknown": true, "settled": true}
	applicationKind = map[string]bool{
		"applied": true, "restart-required": true, "overridden": true, "failed": true, "cancelled": true,
	}
	managementError = map[string]bool{
		"management-required": true, "unaddressable": true, "unknown-plugin": true, "invalid-spec": true,
		"already-installed": true, "ambiguous-install": true, "not-bundle": true, "not-removable": true,
		"stop-profile": true, "bundle-in-use": true, "stale-approval": true, "incompatible-version": true,
		"unsupported-platform": true, "unexpected-package": true, "operation-error": true,
	}
	restartReason = map[string]bool{
		"no-hmr": true, "package-moved": true, "host-module": true, "unmanaged-plugin": true, "module-comparison": true,
	}
)

// ParsePluginOperationRecord validates transport data and discards fields
// outside the diagnostic whitelist; false means malformed, oversized, or
// unsupported (DSH `parsePluginOperationRecord` returning undefined).
func ParsePluginOperationRecord(runID RunID, operation pluginmanager.PluginOperation, transportDropped int) (PluginOperationRecord, bool) {
	if !uuidPattern.MatchString(runID) || transportDropped < 0 {
		return PluginOperationRecord{}, false
	}
	if !uuidPattern.MatchString(operation.ID) || !isoTimePattern.MatchString(operation.Time) {
		return PluginOperationRecord{}, false
	}
	if !operationReason[operation.Reason] || !operationStage[operation.Stage] || !operationPhase[operation.Phase] {
		return PluginOperationRecord{}, false
	}
	if operation.Target != nil && len(*operation.Target) > 256 {
		return PluginOperationRecord{}, false
	}
	if len(operation.Version) > 128 {
		return PluginOperationRecord{}, false
	}
	switch operation.Phase {
	case "settled":
		if !applicationKind[operation.Application] || operation.Changed == nil {
			return PluginOperationRecord{}, false
		}
		if operation.ErrorCode != "" && !managementError[operation.ErrorCode] {
			return PluginOperationRecord{}, false
		}
		if operation.RestartReason != "" && !restartReason[operation.RestartReason] {
			return PluginOperationRecord{}, false
		}
	case "started", "unknown":
		// Fields outside the started/unknown phase are dropped, as DSH's
		// discriminated union does.
		operation.Application, operation.ErrorCode, operation.RestartReason = "", "", ""
		operation.Changed = nil
	}
	return PluginOperationRecord{RunID: runID, Operation: operation, TransportDropped: transportDropped}, true
}

// MarshalPluginOperationRecord encodes one record for the private channel.
func MarshalPluginOperationRecord(record PluginOperationRecord) ([]byte, error) {
	return json.Marshal(record)
}

// InstallOperationDiagnostics observes manager operations after Host startup,
// with bounded concurrent deliveries.
//
// maxPending is the maximum number of outstanding deliveries; excess events
// are counted and omitted. runID is the Host lifetime identity announced
// before profile startup.
func InstallOperationDiagnostics(ctx cordis.Context, send func(PluginOperationRecord) error, maxPending int, runID RunID) error {
	if maxPending < 1 {
		return errors.New("Invalid diagnostic delivery budget")
	}
	var (
		mu       sync.Mutex
		cond     = sync.NewCond(&mu)
		inFlight = 0
		dropped  = 0
		closed   = false
	)
	if _, err := ctx.On(eventOperation, func(args []cordis.Value) cordis.EventResult {
		operation, ok := args[0].(pluginmanager.PluginOperation)
		if !ok {
			return cordis.Continue()
		}
		mu.Lock()
		if closed || inFlight >= maxPending {
			dropped++
			mu.Unlock()
			return cordis.Continue()
		}
		record, valid := ParsePluginOperationRecord(runID, operation, dropped)
		if !valid {
			dropped++
			mu.Unlock()
			return cordis.Continue()
		}
		inFlight++
		mu.Unlock()
		go func() {
			defer func() {
				mu.Lock()
				inFlight--
				cond.Broadcast()
				mu.Unlock()
			}()
			if err := send(record); err != nil {
				// IPC failure does not change the management operation.
				mu.Lock()
				dropped++
				mu.Unlock()
			}
		}()
		return cordis.Continue()
	}); err != nil {
		return err
	}
	_, err := ctx.EffectAsync(func() cordis.AsyncEffect {
		return cordis.AsyncEffect{func(context.Context) error {
			mu.Lock()
			closed = true
			for inFlight > 0 {
				cond.Wait()
			}
			mu.Unlock()
			return nil
		}}
	})
	return err
}

// String renders a record for diagnostics.
func (r PluginOperationRecord) String() string {
	return fmt.Sprintf("%s %s/%s", r.RunID, r.Operation.Stage, r.Operation.Phase)
}
