// Port of DSH packages/experimental/cua/tests/access.spec.ts: the provider's
// browser controls (`cuaAccess`) over application decisions and native
// permission work, plus a real-Gateway end-to-end check of the
// `cuaAccess/*` Remote methods.

package cua

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"testing/fstest"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/registry"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	configeditor "github.com/zeokeel/zeokeel/packages/boot/config-editor"
	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
	ptcruntimenode "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime-node"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

func axSetup(t *testing.T, choice string, options acOptions) *acFixture {
	t.Helper()
	options.install = true
	return acSetup(t, choice, options)
}

// axValue renders an ordered zod output as JSON.
func axValue(t testing.TB, value any, err error) string {
	t.Helper()
	acNoErr(t, err)
	return stringifyJS(value)
}

// axSame compares JSON documents ignoring key order (toEqual).
func axSame(t testing.TB, got string, want any) {
	t.Helper()
	var g, w any
	acMust(t, json.Unmarshal([]byte(got), &g))
	encoded, err := json.Marshal(want)
	acMust(t, err)
	acMust(t, json.Unmarshal(encoded, &w))
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("got %s\nwant %s", got, encoded)
	}
}

// axMatch is toMatchObject over a decoded JSON object.
func axMatch(t testing.TB, got string, want map[string]any) {
	t.Helper()
	var g map[string]any
	acMust(t, json.Unmarshal([]byte(got), &g))
	encoded, _ := json.Marshal(want)
	var w map[string]any
	acMust(t, json.Unmarshal(encoded, &w))
	for key, value := range w {
		if !reflect.DeepEqual(g[key], value) {
			t.Fatalf("[%s] = %v, want %v (in %s)", key, g[key], value, got)
		}
	}
}

func (f *acFixture) applications() CuaApplicationState {
	f.t.Helper()
	state, err := f.cuaAccess().Applications()
	acNoErr(f.t, err)
	return state
}

func (f *acFixture) systemStatus() (string, error) {
	value, err := f.cuaAccess().SystemStatus()
	if err != nil {
		return "", err
	}
	return stringifyJS(value), nil
}

func (f *acFixture) icons() (string, error) {
	value, err := f.cuaAccess().ApplicationIcons()
	if err != nil {
		return "", err
	}
	return stringifyJS(value), nil
}

func TestCuaAccessRequiresAnotherDecisionAfterThePermissionPagePermitsAsking(t *testing.T) {
	f := axSetup(t, acDeny, acOptions{})
	identity := acIdentity(t)
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_ACCESS_DENIED")
	acCount(t, "blocked", len(f.applications().BlockedApps), 1)
	acNoErr(t, f.cuaAccess().RetryApproval(identity.ID))
	acCount(t, "blocked", len(f.applications().BlockedApps), 0)
	_, err := f.run(f.client, acHandle, "")
	acRejects(t, err, "APP_ACCESS_REQUIRED")
	f.answer.nextAnswer(acAnswer("cua-app-access", acAllowSession), nil)
	acNoErr(t, f.selectApp(f.agent, f.newClient(), acHandle, identity))
	acCount(t, "answers", f.answer.count(), 2)
	acNoErr(t, f.cuaAccess().Revoke(identity.ID))
	acNoErr(t, f.cuaAccess().RetryApproval(identity.ID))
	_, err = f.run(f.client, acHandle, "")
	acRejects(t, err, "APP_ACCESS_REQUIRED")
}

func TestCuaAccessPersistsAReusableIdentityAndRevokesItBeforeDispatch(t *testing.T) {
	f := axSetup(t, acAlways, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	acEqual(t, f.grants(), []CuaApplicationGrant{acGrantOf(identity)})
	acNoErr(t, f.cuaAccess().Revoke(identity.ID))
	acCount(t, "grants", len(f.grants()), 0)
	_, err := f.run(f.client, acHandle, "")
	acRejects(t, err, "APP_ACCESS_REVOKED")
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_ACCESS_DENIED")
}

func TestCuaAccessJoinsAnInFlightNativeOperationOnRevocation(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	entered := make(chan struct{})
	pending := acAsync(func() error {
		_, err := Run(f.access, f.client, acHandle, acSignal, acCancellable(entered), nil)
		return err
	})
	acRecv(t, "dispatch", entered)
	acNoErr(t, f.cuaAccess().Revoke(identity.ID))
	acRejects(t, acRecv(t, "operation", pending), "APP_ACCESS_DENIED")
	_, err := f.run(f.client, acHandle, "")
	acRejects(t, err, "APP_ACCESS_REVOKED")
}

func TestCuaAccessWaitsForNativeCancellationToFinish(t *testing.T) {
	for _, action := range []string{"revoke", "dispose"} {
		t.Run(action, func(t *testing.T) {
			f := axSetup(t, acAllowSession, acOptions{})
			identity := acIdentity(t)
			acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
			entered := make(chan context.Context, 1)
			cancelled, release := make(chan struct{}), make(chan struct{})
			pending := acAsync(func() error {
				_, err := Run(f.access, f.client, acHandle, acSignal, func(signal context.Context) (any, error) {
					context.AfterFunc(signal, func() { close(cancelled) })
					entered <- signal
					<-release
					return nil, nil
				}, nil)
				return err
			})
			operationSignal := acRecv(t, "dispatch", entered)
			closing := acAsync(func() error {
				if action == "revoke" {
					return f.cuaAccess().Revoke(identity.ID)
				}
				f.install.dispose()
				return nil
			})
			acRecv(t, "cancellation", cancelled)
			time.Sleep(20 * time.Millisecond)
			if operationSignal.Err() == nil {
				t.Fatal("operation signal not aborted")
			}
			select {
			case err := <-closing:
				t.Fatalf("%s finished before native cancellation settled: %v", action, err)
			default:
			}
			close(release)
			acNoErr(t, acRecv(t, action, closing))
			acRejects(t, acRecv(t, "operation", pending), "")
		})
	}
}

func TestCuaAccessFailsClosedWithoutAHumanAnswerer(t *testing.T) {
	f := axSetup(t, acAlways, acOptions{readOnly: true, noQuestions: true})
	identity := acIdentity(t)
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_APPROVAL_UNAVAILABLE")
	acMountQuestions(t, f.ctx)
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_ACCESS_DENIED")
	acCount(t, "saves", f.saves(), 0)
	if f.applications().PersistentAvailable {
		t.Fatal("persistence reported available")
	}
}

func TestCuaAccessProjectsTaskDecisionsAndForgetsADisposedTask(t *testing.T) {
	f := axSetup(t, acAlways, acOptions{})
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, acIdentity(t)))
	acCount(t, "allowed", len(f.applications().AllowedApps), 1)
	f.external(t)
	_, err := f.run(f.client, acHandle, "")
	acRejects(t, err, "APP_ACCESS_REVOKED")
	acNoErr(t, f.owner.Dispose())
	f.access.Forget(f.agent)
}

func TestCuaAccessRefusesToPromiseRevocationWithoutPersistence(t *testing.T) {
	identity := acIdentity(t)
	grant := acGrantOf(identity)
	f := axSetup(t, acDeny, acOptions{initial: []CuaApplicationGrant{grant}, readOnly: true})
	acRejects(t, f.cuaAccess().Revoke(identity.ID), "cannot be saved")
	acEqual(t, f.grants(), []CuaApplicationGrant{grant})
}

func TestCuaAccessChecksNativePermissionsWithoutConvertingARequestIntoAGrant(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	acEqual(t, f.applications(), CuaApplicationState{AllowedApps: []CuaApplicationGrant{}, BlockedApps: []CuaApplicationGrant{}, PersistentAvailable: true})
	status, err := f.systemStatus()
	acNoErr(t, err)
	axMatch(t, status, map[string]any{"platform": "darwin", "accessibility": false, "screenRecording": false})
	value, err := f.cuaAccess().RequestPermission("accessibility", "en")
	requested := axValue(t, value, err)
	axMatch(t, requested, map[string]any{"platform": "darwin", "accessibility": false})
	acNoErr(t, f.cuaAccess().OpenSettings("screenRecording", "en"))
	transport := f.native.at(1)
	requests := transport.snapshot()
	axSame(t, acJSON(t, requests[1]), acRequest{Method: "requestPermission", Params: map[string]any{"method": "requestPermission", "permission": "accessibility", "locale": "en"}})
	axSame(t, acJSON(t, requests[2]), acRequest{Method: "openPermissionSettings", Params: map[string]any{"method": "openPermissionSettings", "permission": "screenRecording", "locale": "en"}})
	transport.reply(acReply{transport: errors.New("transport ended")})
	_, err = f.systemStatus()
	acRejects(t, err, "transport ended")
	status, err = f.systemStatus()
	acNoErr(t, err)
	axMatch(t, status, map[string]any{"platform": "darwin", "screenRecording": false})
	acCount(t, "transport disposals", transport.disposeCalls(), 1)
	f.install.dispose()
	_, err = f.systemStatus()
	acRejects(t, err, "")
	acRejects(t, f.cuaAccess().Revoke(identity.ID), "")
}

func TestCuaAccessDoesNotOpenAReplacementControlConnectionAfterDisposalBegins(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	_, err := f.systemStatus()
	acNoErr(t, err)
	control := f.native.at(-1)
	entered, release := control.blockDispose(t)
	control.exit()
	acWaitFor(t, "control failure", control.closed)
	pending := acAsync(func() error { _, err := f.systemStatus(); return err })
	acRecv(t, "control cleanup", entered)
	count := f.native.count()
	closing := acAsync(func() error { f.install.dispose(); return nil })
	acWaitFor(t, "disposal start", f.access.lifetime.aborted)
	release()
	acRecv(t, "disposal", closing)
	acRejects(t, acRecv(t, "status", pending), "")
	acCount(t, "instances", f.native.count(), count)
}

func TestCuaAccessIsolatesOtherTasksWhileRevokingAndForgettingOneDecision(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	owner := f.createAgent("another-cua-task")
	otherClient := f.newClient()
	other := identity
	other.ID = acID("b")
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	acNoErr(t, f.selectApp(f.agent, f.client, "other-app", other))
	acNoErr(t, f.selectApp(owner.Agent, otherClient, "other-app", other))
	acNoErr(t, f.cuaAccess().RetryApproval(identity.ID))
	started, release := make(chan struct{}), make(chan struct{})
	continuing := make(chan bool, 1)
	go func() {
		result, err := Run(f.access, otherClient, "other-app", acSignal, func(signal context.Context) (bool, error) {
			close(started)
			<-release
			return signal.Err() == nil, nil
		}, nil)
		continuing <- err == nil && result
	}()
	acRecv(t, "dispatch", started)
	acNoErr(t, f.cuaAccess().Revoke(identity.ID))
	close(release)
	if !acRecv(t, "operation", continuing) {
		t.Fatal("other task's operation was cancelled")
	}
	f.access.Forget(f.agent)
	got, err := f.run(otherClient, "other-app", "still allowed")
	acResolves(t, got, err, "still allowed")
	acNoErr(t, owner.Dispose())
}

func TestCuaAccessRemovesAGrantWhoseSaveIsPendingWhenAnotherTaskRevokes(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	owner := f.createAgent("cua-concurrent-save")
	client := f.newClient()
	entered, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	f.onSave(func(grants []CuaApplicationGrant, commit func() error, original func([]CuaApplicationGrant, func() error) error) error {
		close(entered)
		<-release
		return original(grants, commit)
	})
	f.answer.nextAnswer(acAnswer("cua-app-access", acAlways), nil)
	selection := acAsync(func() error { return f.selectApp(owner.Agent, client, acHandle, identity) })
	acRecv(t, "pending save", entered)
	revoked := acAsync(func() error { return f.cuaAccess().Revoke(identity.ID) })
	close(release)
	acNoErr(t, acRecv(t, "revoke", revoked))
	acRecv(t, "selection", selection)
	acCount(t, "grants", len(f.grants()), 0)
	acCount(t, "saves", f.saves(), 2)
	if !client.Disposed() || !f.client.Disposed() {
		t.Fatal("clients not disposed")
	}
	acRejects(t, f.selectApp(owner.Agent, f.newClient(), acHandle, identity), "APP_ACCESS_DENIED")
}

func TestCuaAccessKeepsRevokedHelperHandlesInvalidAfterApprovalAgain(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	acNoErr(t, f.cuaAccess().Revoke(identity.ID))
	if !f.client.Disposed() {
		t.Fatal("client not disposed")
	}
	acNoErr(t, f.cuaAccess().RetryApproval(identity.ID))
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "NATIVE_CLOSED")
	replacement := f.newClient()
	acNoErr(t, f.selectApp(f.agent, replacement, "replacement-app", identity))
	_, err := Run(f.access, f.client, acHandle, acSignal, func(context.Context) (string, error) {
		t.Fatal("stale dispatch ran")
		return "stale window", nil
	}, nil)
	acRejects(t, err, "APP_ACCESS_REQUIRED")
	got, err := f.run(replacement, "replacement-app", "fresh window")
	acResolves(t, got, err, "fresh window")
}

func TestCuaAccessProjectsRestoredPersistentGrantsWithoutShowingThemBlocked(t *testing.T) {
	f := axSetup(t, acDeny, acOptions{})
	identity := acIdentity(t)
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_ACCESS_DENIED")
	grant := acGrantOf(identity)
	f.external(t, grant)
	acCount(t, "blocked", len(f.applications().BlockedApps), 0)
	acNoErr(t, f.selectApp(f.agent, f.newClient(), acHandle, identity))
	acEqual(t, f.applications().AllowedApps, []CuaApplicationGrant{grant})
	acCount(t, "answers", f.answer.count(), 1)
}

func TestCuaAccessKeepsAccessRevokedWhenHelperCleanupFails(t *testing.T) {
	f := axSetup(t, acAlways, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	f.native.channelOf(f.client).failDisposeOnce(errors.New("process range did not exit"))
	acRejects(t, f.cuaAccess().Revoke(identity.ID), "helper cleanup failed")
	acCount(t, "grants", len(f.grants()), 0)
	if !f.client.Disposed() {
		t.Fatal("client not disposed")
	}
	_, err := Run(f.access, f.client, acHandle, acSignal, func(context.Context) (string, error) {
		t.Fatal("dispatch ran")
		return "unexpected input", nil
	}, nil)
	acRejects(t, err, "APP_ACCESS_REVOKED")
}

func TestCuaAccessRejectsAnAnswerForAHelperThatExitsDuringTheQuestion(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	entered, resolve := f.answer.pending(t)
	selected := acAsync(func() error { return f.selectApp(f.agent, f.client, acHandle, identity) })
	acRecv(t, "question", entered)
	f.client.Invalidate()
	resolve(acAnswer("cua-app-access", acAllowSession), nil)
	acRejects(t, acRecv(t, "selection", selected), "NATIVE_CLOSED")
	acNoErr(t, f.selectApp(f.agent, f.newClient(), acHandle, identity))
	acCount(t, "answers", f.answer.count(), 2)
}

func TestCuaAccessKeepsOtherSessionGrantsAfterRevocationWithFreshHandles(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	other := identity
	other.ID = acID("b")
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	acNoErr(t, f.selectApp(f.agent, f.client, "other-application", other))
	acNoErr(t, f.cuaAccess().Revoke(identity.ID))
	_, err := f.run(f.client, "other-application", "old handle")
	acRejects(t, err, "NATIVE_CLOSED")
	acEqual(t, acIDs(f.applications().BlockedApps), []CuaApplicationId{identity.ID})
	replacement := f.newClient()
	acNoErr(t, f.selectApp(f.agent, replacement, "other-application", other))
	got, err := f.run(replacement, "other-application", "new handle")
	acResolves(t, got, err, "new handle")
	acCount(t, "answers", f.answer.count(), 2)
}

func TestCuaAccessDoesNotLetAStaleRevokedTaskInvalidateARestoredGrant(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	acNoErr(t, f.cuaAccess().Revoke(identity.ID))
	f.external(t, acGrantOf(identity))
	owner := f.createAgent("cua-restored-grant")
	replacement := f.newClient()
	acNoErr(t, f.selectApp(owner.Agent, replacement, acHandle, identity))
	_, err := f.run(f.client, acHandle, "stale")
	acRejects(t, err, "APP_ACCESS_REVOKED")
	if replacement.Disposed() {
		t.Fatal("replacement disposed")
	}
	got, err := f.run(replacement, acHandle, "restored")
	acResolves(t, got, err, "restored")
}

func TestCuaAccessOffersFixedApprovalWithNativeMetadataButKeepsIconsOutOfGrants(t *testing.T) {
	f := axSetup(t, acAlways, acOptions{})
	identity := acIdentity(t)
	icon := "data:image/png;base64,aWNvbg=="
	acNoErr(t, f.access.Select(f.agent, f.client, acHandle, identity, acSignal, icon))
	intent := f.answer.request(0).Questions[0].Intent
	if intent.Kind != "approval" || intent.Approve != acAllowSession || intent.Reject != acDeny || intent.Always == nil ||
		*intent.Always != acAlways || intent.Subject.Name != identity.Name || intent.Subject.Icon != icon {
		t.Fatalf("intent = %s", acJSON(t, intent))
	}
	acEqual(t, f.grants(), []CuaApplicationGrant{{ID: identity.ID, Name: identity.Name, ExecutablePath: identity.ExecutablePath}})
}

func TestCuaAccessReadsDecisionsWithoutNativeWorkAndIconsSeparately(t *testing.T) {
	f := axSetup(t, acAlways, acOptions{})
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, acIdentity(t)))
	acEqual(t, f.applications().AllowedApps, f.grants())
	acCount(t, "instances", f.native.count(), 1)
	_, err := f.systemStatus()
	acNoErr(t, err)
	control := f.native.at(-1)
	gate := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	})
	icon := map[string]any{acExecutablePath: "data:image/png;base64,aWNvbg=="}
	control.reply(acReply{result: icon, gate: gate})
	type iconResult struct {
		value string
		err   error
	}
	icons := make(chan iconResult, 1)
	go func() { v, err := f.icons(); icons <- iconResult{v, err} }()
	acEqual(t, f.applications().AllowedApps, f.grants())
	close(gate)
	result := acRecv(t, "icons", icons)
	acNoErr(t, result.err)
	axSame(t, result.value, icon)
	if raw := acJSON(t, f.grants()[0]); json.Valid([]byte(raw)) && containsKey(raw, "icon") {
		t.Fatal(raw)
	}
}

func containsKey(raw, key string) bool {
	var m map[string]any
	_ = json.Unmarshal([]byte(raw), &m)
	_, ok := m[key]
	return ok
}

func TestCuaAccessSkipsIconWorkForNoApplicationsAndPropagatesIconFailures(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	icons, err := f.icons()
	acNoErr(t, err)
	axSame(t, icons, map[string]any{})
	acCount(t, "instances", f.native.count(), 1)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	icons, err = f.icons()
	acNoErr(t, err)
	axSame(t, icons, map[string]any{})
	acCount(t, "instances", f.native.count(), 1)
	f.external(t, acGrantOf(identity))
	_, err = f.systemStatus()
	acNoErr(t, err)
	f.native.at(-1).reply(acReply{transport: errors.New("icons unavailable")})
	_, err = f.icons()
	acRejects(t, err, "icons unavailable")
	acCount(t, "allowed", len(f.applications().AllowedApps), 1)
	status, err := f.systemStatus()
	acNoErr(t, err)
	axMatch(t, status, map[string]any{"platform": "darwin", "accessibility": false})
}

func TestCuaAccessLoadsASavedShellIconWithoutAnExecutablePath(t *testing.T) {
	f := axSetup(t, acAlways, acOptions{})
	identity := acIdentity(t)
	iconPath := `shell:AppsFolder\Package!App`
	f.external(t, CuaApplicationGrant{ID: identity.ID, Name: identity.Name, IconPath: iconPath})
	_, err := f.systemStatus()
	acNoErr(t, err)
	control := f.native.at(-1)
	control.reply(acReply{result: map[string]any{iconPath: "data:image/png;base64,aWNvbg=="}})
	icons, err := f.icons()
	acNoErr(t, err)
	axSame(t, icons, map[string]any{iconPath: "data:image/png;base64,aWNvbg=="})
	requests := control.snapshot()
	axSame(t, acJSON(t, requests[len(requests)-1]), acRequest{Method: "applicationIcons", Params: map[string]any{"paths": []any{iconPath}}})
}

func TestCuaAccessKeepsRefusedApplicationsVisibleWithoutAnIconTarget(t *testing.T) {
	f := axSetup(t, acDeny, acOptions{})
	application := acIdentity(t)
	application.Name, application.ExecutablePath = "Windows application", `C:\App.exe`
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, application), "APP_ACCESS_DENIED")
	current := f.applications()
	acCount(t, "allowed", len(current.AllowedApps), 0)
	acEqual(t, current.BlockedApps, []CuaApplicationGrant{{ID: application.ID, Name: application.Name, ExecutablePath: application.ExecutablePath}})
	acCount(t, "instances", f.native.count(), 1)
	acCount(t, "client requests", len(f.native.at(0).snapshot()), 0)
	acNoErr(t, f.cuaAccess().RetryApproval(application.ID))
	acCount(t, "blocked", len(f.applications().BlockedApps), 0)
	acCount(t, "answers", f.answer.count(), 1)
}

func TestCuaAccessPublishesWindowsGrantsAndRevocationsWhileIconsArePending(t *testing.T) {
	f := axSetup(t, acAlways, acOptions{})
	identity := acIdentity(t)
	previous := CuaApplicationGrant{ID: identity.ID, Name: "Previous label", ExecutablePath: acExecutablePath}
	current := identity
	current.IconPath = acExecutablePath
	f.external(t, previous)
	_, err := f.systemStatus()
	acNoErr(t, err)
	control := f.native.at(-1)
	gate := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	})
	icon := map[string]any{acExecutablePath: "data:image/png;base64,aWNvbg=="}
	control.reply(acReply{result: icon, gate: gate})
	type iconResult struct {
		value string
		err   error
	}
	icons := make(chan iconResult, 1)
	go func() { v, err := f.icons(); icons <- iconResult{v, err} }()
	acWaitFor(t, "icon request", func() bool { return len(control.snapshot()) == 2 })
	axSame(t, acJSON(t, control.snapshot()[1]), acRequest{Method: "applicationIcons", Params: map[string]any{"paths": []any{acExecutablePath}}})
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, current))
	allowed := f.applications().AllowedApps
	if len(allowed) != 1 || allowed[0].ID != current.ID || allowed[0].Name != current.Name || allowed[0].IconPath != current.IconPath {
		t.Fatalf("allowed = %s", acJSON(t, allowed))
	}
	acNoErr(t, f.cuaAccess().Revoke(current.ID))
	acCount(t, "allowed", len(f.applications().AllowedApps), 0)
	close(gate)
	result := acRecv(t, "icons", icons)
	acNoErr(t, result.err)
	axSame(t, result.value, icon)
	acCount(t, "control requests", len(control.snapshot()), 2)
}

func TestCuaAccessKeepsASavedWindowsAppCurrentWithOnlyAShellIconTarget(t *testing.T) {
	identity := acIdentity(t)
	grant := CuaApplicationGrant{ID: identity.ID, Name: identity.Name, IconPath: `shell:AppsFolder\Package!App`}
	f := axSetup(t, acAlways, acOptions{initial: []CuaApplicationGrant{grant}})
	_, err := f.systemStatus()
	acNoErr(t, err)
	control := f.native.at(-1)
	control.reply(acReply{result: map[string]any{grant.IconPath: "data:image/png;base64,aWNvbg=="}})
	acEqual(t, f.applications().AllowedApps, []CuaApplicationGrant{grant})
	icons, err := f.icons()
	acNoErr(t, err)
	axSame(t, icons, map[string]any{grant.IconPath: "data:image/png;base64,aWNvbg=="})
	requests := control.snapshot()
	acCount(t, "control requests", len(requests), 2)
	axSame(t, acJSON(t, requests[1]), acRequest{Method: "applicationIcons", Params: map[string]any{"paths": []any{grant.IconPath}}})
	acCount(t, "answers", f.answer.count(), 0)
}

func TestCuaAccessKeepsPathlessGrantsManageableWithoutRequestingIcons(t *testing.T) {
	identity := acIdentity(t)
	grant := CuaApplicationGrant{ID: identity.ID, Name: identity.Name}
	f := axSetup(t, acAlways, acOptions{initial: []CuaApplicationGrant{grant}})
	acEqual(t, f.applications().AllowedApps, []CuaApplicationGrant{grant})
	icons, err := f.icons()
	acNoErr(t, err)
	axSame(t, icons, map[string]any{})
	acCount(t, "instances", f.native.count(), 1)
	acCount(t, "client requests", len(f.native.at(0).snapshot()), 0)
	acNoErr(t, f.cuaAccess().Revoke(identity.ID))
	acCount(t, "allowed", len(f.applications().AllowedApps), 0)
}

func TestCuaAccessPreservesCapturedLaunchMetadataSeparatelyFromTheParent(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	_, err := f.systemStatus()
	acNoErr(t, err)
	launch := map[string]any{"name": "Visual Studio Code", "path": "/Applications/Visual Studio Code.app", "icon": "data:image/png;base64,aWNvbg=="}
	status := map[string]any{"platform": "darwin", "accessibility": false, "screenRecording": false,
		"helper": map[string]any{"pid": 9}, "parent": map[string]any{"pid": 1, "path": "/sbin/launchd"}, "launchApplication": launch}
	f.native.at(-1).reply(acReply{result: status})
	got, err := f.systemStatus()
	acNoErr(t, err)
	axSame(t, got, status)
}

func TestCuaAccessRejectsAnInvalidMacOSPIDFromPermissionDiagnostics(t *testing.T) {
	for _, c := range []struct {
		field string
		info  map[string]any
	}{
		{"helper", map[string]any{}}, {"parent", map[string]any{}}, {"helper", map[string]any{"pid": 0}},
		{"parent", map[string]any{"pid": -1}}, {"helper", map[string]any{"pid": 1.5}}, {"parent", map[string]any{"pid": "1"}},
	} {
		t.Run(c.field+acJSON(t, c.info), func(t *testing.T) {
			f := axSetup(t, acAllowSession, acOptions{})
			_, err := f.systemStatus()
			acNoErr(t, err)
			status := map[string]any{"platform": "darwin", "accessibility": false, "screenRecording": false,
				"helper": map[string]any{"pid": 9}, "parent": map[string]any{"pid": 1}}
			status[c.field] = c.info
			f.native.at(-1).reply(acReply{result: status})
			_, err = f.systemStatus()
			var zodErr *ZodError
			if !errors.As(err, &zodErr) || len(zodErr.Issues) == 0 {
				t.Fatalf("err = %v, want a ZodError", err)
			}
			acEqual(t, zodErr.Issues[0].Path, []any{c.field, "pid"})
		})
	}
}

func TestCuaAccessOmitsTheWindowsHelperPIDButKeepsItsNameAndPath(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	_, err := f.systemStatus()
	acNoErr(t, err)
	status := map[string]any{"platform": "windows", "sessionLocked": nil, "captureAvailable": true, "elevated": false}
	helper := map[string]any{"name": "dsh-cua-windows", "path": "C:/fixture/dsh-cua-windows.exe"}
	reply := map[string]any{"helper": map[string]any{"name": helper["name"], "path": helper["path"], "pid": 4}}
	for k, v := range status {
		reply[k] = v
	}
	f.native.at(-1).reply(acReply{result: reply})
	got, err := f.systemStatus()
	acNoErr(t, err)
	status["helper"] = helper
	axSame(t, got, status)
}

func TestCuaAccessOmitsSessionOnlyGrantsAndRetainsThemAfterAnotherSessionSaves(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	other := identity
	other.ID, other.Name, other.ExecutablePath = acID("b"), "Another application", "/Applications/Other.app"
	acNoErr(t, f.selectApp(f.agent, f.client, "other-application", other))
	acEqual(t, f.applications(), CuaApplicationState{AllowedApps: []CuaApplicationGrant{}, BlockedApps: []CuaApplicationGrant{}, PersistentAvailable: true})
	owner := f.createAgent("cua-always-allow")
	f.answer.nextAnswer(acAnswer("cua-app-access", acAlways), nil)
	acNoErr(t, f.selectApp(owner.Agent, f.newClient(), acHandle, identity))
	state := f.applications()
	acEqual(t, acIDs(state.AllowedApps), []CuaApplicationId{identity.ID})
	acCount(t, "blocked", len(state.BlockedApps), 0)
	got, err := f.run(f.client, acHandle, "still allowed")
	acResolves(t, got, err, "still allowed")
}

func TestCuaAccessRejectsInvalidIdentitiesBeforeTouchingStorageOrHandles(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	invalid := CuaApplicationId("../another-profile")
	acRejects(t, f.cuaAccess().Revoke(invalid), "")
	acRejects(t, f.cuaAccess().RetryApproval(invalid), "")
	acCount(t, "saves", f.saves(), 0)
	if f.client.Disposed() {
		t.Fatal("client disposed")
	}
}

func TestCuaAccessDoesNotReactivateOldHandlesWhenAGrantIsRevokedAndRestored(t *testing.T) {
	f := axSetup(t, acAlways, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	f.external(t)
	f.external(t, acGrantOf(identity))
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_ACCESS_DENIED")
	if !f.client.Disposed() {
		t.Fatal("client not disposed")
	}
	acNoErr(t, f.selectApp(f.agent, f.newClient(), acHandle, identity))
	acCount(t, "answers", f.answer.count(), 1)
}

func TestCuaAccessRetiresAControlConnectionAfterReportingFailedCleanup(t *testing.T) {
	f := axSetup(t, acAllowSession, acOptions{})
	_, err := f.systemStatus()
	acNoErr(t, err)
	previous := f.native.at(-1)
	previous.failDisposeOnce(errors.New("cleanup was not acknowledged"))
	previous.exit()
	acWaitFor(t, "control failure", previous.closed)
	_, err = f.systemStatus()
	acRejects(t, err, "cleanup was not acknowledged")
	status, err := f.systemStatus()
	acNoErr(t, err)
	axMatch(t, status, map[string]any{"platform": "darwin"})
	if f.native.at(-1) == previous {
		t.Fatal("control connection not replaced")
	}
	acCount(t, "previous disposals", previous.disposeCalls(), 1)
}

func TestCuaAccessPreservesProviderAndTransportSettingsFailures(t *testing.T) {
	native := NewNativeError("NATIVE_EXIT", "helper exited", nil)
	transport := errors.New("transport ended")
	for _, c := range []struct {
		name  string
		reply acReply
		check func(t *testing.T, err error)
	}{
		{"SETTINGS_UNAVAILABLE", acReply{code: "SETTINGS_UNAVAILABLE", message: "请手动打开系统设置"}, func(t *testing.T, err error) {
			// A native refusal crosses the helper protocol, so the code and
			// message are preserved rather than the object identity.
			want := NewNativeError("SETTINGS_UNAVAILABLE", "请手动打开系统设置", nil)
			got, ok := AsNativeError(err)
			if !ok || got.Code != want.Code || got.Message != want.Message {
				t.Fatalf("err = %v", err)
			}
		}},
		{"transport", acReply{transport: transport}, func(t *testing.T, err error) {
			if !errors.Is(err, transport) {
				t.Fatalf("err = %v, want the transport failure", err)
			}
		}},
		{"NATIVE_EXIT", acReply{transport: native}, func(t *testing.T, err error) {
			if got, _ := AsNativeError(err); got != native {
				t.Fatalf("err = %v, want the identical NativeError", err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := axSetup(t, acAllowSession, acOptions{})
			_, err := f.systemStatus()
			acNoErr(t, err)
			f.native.at(-1).reply(c.reply)
			c.check(t, f.cuaAccess().OpenSettings("accessibility", "en"))
		})
	}
}

// ---------------------------------------------------------------------------
// PTC retention through the profile editor and Loader reload

// axPtcRuntime is the fixture runtime whose retention follows its profile
// configuration (DSH provides a plain `ptcRuntime` object).
type axPtcRuntime struct {
	ptcruntime.PtcRuntime
	format ptcruntime.PtcProgramFormat
	config map[string]any
}

func (r *axPtcRuntime) ProgramFormat() ptcruntime.PtcProgramFormat { return r.format }
func (r *axPtcRuntime) RetainsState() bool {
	mode, _ := r.config["executionMode"].(string)
	return mode != "" && mode != ptcruntimenode.ExecutionPerCall
}

type axPtcPlugin struct {
	format  ptcruntime.PtcProgramFormat
	configs *[]map[string]any
}

func (p *axPtcPlugin) Name() string { return "cua-test-ptc-runtime" }
func (p *axPtcPlugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config := map[string]any{}
	if encoded, err := json.Marshal(value); err == nil {
		_ = json.Unmarshal(encoded, &config)
	}
	*p.configs = append(*p.configs, config)
	_, err := ctx.Provide(ptcruntime.Key, ptcruntime.PtcRuntime(&axPtcRuntime{format: p.format, config: config}))
	return err
}

// axMountPtcProfile mounts config-editor and a `ptc-runtime` profile row
// through the real Loader, as the agent-default-model tests do.
func axMountPtcProfile(t *testing.T, root cordis.Context, format ptcruntime.PtcProgramFormat, config map[string]any) *[]map[string]any {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	acMust(t, err)
	dir := filepath.Join(home, "profiles", "test")
	acMust(t, appboot.InitProfile(dir, []string{"test-bundle"}))
	bundle := filepath.Join(dir, "node_modules", "test-bundle")
	acMust(t, os.MkdirAll(bundle, 0o755))
	acMust(t, os.WriteFile(filepath.Join(home, "package.json"), []byte(`{"name":"test-installation"}`+"\n"), 0o644))
	acMust(t, os.WriteFile(filepath.Join(bundle, "package.json"), []byte(`{"name":"test-bundle","version":"1.0.0","dsh":{"bundle":{"patch":"cordis.patch.yml"}}}`), 0o644))
	rows, _ := json.Marshal([]any{map[string]any{"insert": []any{
		map[string]any{"id": "config-editor", "name": "cordis:editor"},
		map[string]any{"id": "ptc-runtime", "name": "cordis:ptc", "config": config},
	}}})
	acMust(t, os.WriteFile(filepath.Join(bundle, appboot.ProfilePatchFilename), rows, 0o644))
	acMust(t, os.WriteFile(filepath.Join(dir, "cordis.yml"), []byte("[]\n"), 0o644))
	profile := &appboot.ProfileContext{
		Name: "test", StartedBundles: []string{"test-bundle"}, Dir: dir, PatchPath: filepath.Join(dir, appboot.ProfilePatchFilename),
		InstallAnchor: filepath.Join(home, "package.json"), Cwd: home, Home: home, OverlayPaths: []string{},
		Options: appboot.ProfileOptions{Bundles: fstest.MapFS{}},
	}
	acMust(t, os.WriteFile(profile.PatchPath, []byte(appboot.ProfilePatchTemplate), 0o644))
	_, err = root.Provide(appboot.ProfileContextKey, profile)
	acMust(t, err)
	configs := &[]map[string]any{}
	l, _, err := loader.Start(root, loader.Options{BaseDir: home, Builtins: map[string]registry.Factory{
		"editor": func() cordis.Plugin { return &configeditor.Plugin{} },
		"ptc":    func() cordis.Plugin { return &axPtcPlugin{format: format, configs: configs} },
	}})
	acMust(t, err)
	patches, err := appboot.ReadProfilePatches("test", profile, nil)
	acMust(t, err)
	_, err = appboot.MountRootInclude(l, filepath.Join(dir, "cordis.yml"), patches)
	acMust(t, err)
	root.WhenIdle()
	return configs
}

func TestCuaAccessEnablesRetentionForEffectiveProgramSemanticsWithOneProfileEdit(t *testing.T) {
	for _, format := range []ptcruntime.PtcProgramFormat{ptcruntimenode.FormatFunctionBody, ptcruntimenode.FormatRepl,
		ptcruntimenode.FormatScript, ptcruntimenode.FormatScopedRepl} {
		t.Run(string(format), func(t *testing.T) {
			f := axSetup(t, acAllowSession, acOptions{})
			acEqual(t, f.cuaAccess().PtcConfiguration(), PtcConfiguration{Persistent: false, Writable: false})
			acRejects(t, f.cuaAccess().EnablePersistentPtc(), "no editable profile entry")
			script := format == ptcruntimenode.FormatScript
			// Effective mode can come from a lower profile; stale local flags
			// must be replaced.
			configs := axMountPtcProfile(t, f.ctx, format, map[string]any{"timeoutMs": 4200, "scriptPersistence": true, "replScoped": script})
			acEqual(t, f.cuaAccess().PtcConfiguration(), PtcConfiguration{Persistent: false, Writable: true})
			acCount(t, "runtime activations", len(*configs), 1)
			acNoErr(t, f.cuaAccess().EnablePersistentPtc())
			f.ctx.WhenIdle()
			acEqual(t, f.cuaAccess().PtcConfiguration(), PtcConfiguration{Persistent: true, Writable: true})
			mode := ptcruntimenode.ExecutionPersistentInMemory
			if script {
				mode = ptcruntimenode.ExecutionVMScript
			}
			axSame(t, acJSON(t, (*configs)[len(*configs)-1]), map[string]any{"timeoutMs": 4200, "executionMode": mode,
				"scriptPersistence": script, "replScoped": !script})
			activations := len(*configs)
			acNoErr(t, f.cuaAccess().EnablePersistentPtc())
			f.ctx.WhenIdle()
			acCount(t, "runtime activations", len(*configs), activations)
		})
	}
}

func TestCuaAccessRunsScopedReplProgramsAfterEnablingPersistence(t *testing.T) {
	t.Skip("DSH runs this through the real Node PTC runtime (fs-local, subprocess-local, sandbox-local, sandbox-policy); " +
		"the profile edit and reload path is covered by TestCuaAccessEnablesRetentionForEffectiveProgramSemanticsWithOneProfileEdit " +
		"and scoped-REPL execution by packages/ptc-runtime/ptc-runtime-node tests")
}

// ---------------------------------------------------------------------------
// Real Gateway: `cuaAccess/*` Remote methods end to end

func TestCuaAccessRemoteMethodsThroughTheGateway(t *testing.T) {
	f := axSetup(t, acDeny, acOptions{})
	g := newACGateway(t, f.ctx)
	identity := acIdentity(t)
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_ACCESS_DENIED")

	got, err := g.invoke("applications", nil)
	acNoErr(t, err)
	axSame(t, got, map[string]any{"allowedApps": []any{}, "persistentAvailable": true,
		"blockedApps": []any{map[string]any{"id": string(identity.ID), "name": identity.Name, "executablePath": acExecutablePath}}})

	got, err = g.invoke("applicationIcons", nil)
	acNoErr(t, err)
	axSame(t, got, map[string]any{})
	control := f.native.at(-1)

	got, err = g.invoke("systemStatus", nil)
	acNoErr(t, err)
	axSame(t, got, acDefaultReply("permissionStatus"))

	got, err = g.invoke("requestPermission", map[string]any{"permission": "accessibility", "locale": "zh"})
	acNoErr(t, err)
	axSame(t, got, acDefaultReply("requestPermission"))
	got, err = g.invoke("openSettings", map[string]any{"permission": "screenRecording", "locale": "en"})
	acNoErr(t, err)
	axSame(t, got, nil)
	requests := control.snapshot()
	axSame(t, acJSON(t, requests[len(requests)-2:]), []acRequest{
		{Method: "requestPermission", Params: map[string]any{"method": "requestPermission", "permission": "accessibility", "locale": "zh"}},
		{Method: "openPermissionSettings", Params: map[string]any{"method": "openPermissionSettings", "permission": "screenRecording", "locale": "en"}},
	})

	got, err = g.invoke("ptcConfiguration", nil)
	acNoErr(t, err)
	axSame(t, got, map[string]any{"persistent": false, "writable": false})
	_, err = g.invoke("enablePersistentPtc", nil)
	acRejects(t, err, "no editable profile entry")

	_, err = g.invoke("retryApproval", map[string]any{"id": string(identity.ID)})
	acNoErr(t, err)
	got, err = g.invoke("applications", nil)
	acNoErr(t, err)
	axSame(t, got, map[string]any{"allowedApps": []any{}, "blockedApps": []any{}, "persistentAvailable": true})

	f.answer.nextAnswer(acAnswer("cua-app-access", acAlways), nil)
	acNoErr(t, f.selectApp(f.agent, f.newClient(), acHandle, identity))
	got, err = g.invoke("applications", nil)
	acNoErr(t, err)
	axMatch(t, got, map[string]any{"allowedApps": []any{map[string]any{"id": string(identity.ID), "name": identity.Name, "executablePath": acExecutablePath}}})

	_, err = g.invoke("revoke", map[string]any{"id": "../another-profile"})
	acRejects(t, err, "")
	_, err = g.invoke("revoke", map[string]any{"id": string(identity.ID)})
	acNoErr(t, err)
	got, err = g.invoke("applications", nil)
	acNoErr(t, err)
	axSame(t, got, map[string]any{"allowedApps": []any{}, "blockedApps": []any{map[string]any{"id": string(identity.ID),
		"name": identity.Name, "executablePath": acExecutablePath}}, "persistentAvailable": true})
}
