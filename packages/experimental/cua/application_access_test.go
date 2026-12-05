// Port of DSH packages/experimental/cua/tests/application-access.spec.ts:
// application decisions are checked at dispatch and revocation cancels
// owned work.

package cua

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	userquestions "github.com/zeokeel/zeokeel/packages/interaction/user-questions"
)

func TestApplicationAccessLearnsAttributesAcrossObservations(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	launcher := acAlias(t, "a", map[string][]string{"windows.aumid": {"Example.App"}})
	runtime := acAlias(t, "b", map[string][]string{"windows.aumid": {"Example.App"}, "windows.executablePath": {`C:\APP\APP.EXE`}})
	later := acAlias(t, "c", map[string][]string{"windows.executablePath": {`C:\APP\APP.EXE`}})
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, launcher))
	acNoErr(t, f.selectApp(f.agent, f.client, "runtime", runtime))
	next := f.createAgent("attribute-next-session")
	client := f.newClient()
	acNoErr(t, f.selectApp(next.Agent, client, "later", later))
	acCount(t, "answers", f.answer.count(), 1)
	status, err := f.access.Status()
	acNoErr(t, err)
	acCount(t, "allowed", len(status.AllowedApps), 1)
	if strings.Contains(acJSON(t, f.grants()[0]), "attributes") {
		t.Fatal("grant carries attributes")
	}
	acNoErr(t, f.access.Revoke(launcher.ID))
	_, err = f.run(f.client, acHandle, "read")
	acRejects(t, err, "APP_ACCESS_REVOKED")
	_, err = f.run(client, "later", "read")
	acRejects(t, err, "APP_ACCESS_REVOKED")
	fresh := f.createAgent("attribute-after-revoke")
	acNoErr(t, f.selectApp(fresh.Agent, f.newClient(), acHandle, later))
	acCount(t, "answers", f.answer.count(), 2)
}

func TestApplicationAccessKeepsLearnedSessionPermissionsScopedToTheSession(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, acAlias(t, "a", map[string][]string{"windows.aumid": {"Example.App"}})))
	runtime := acAlias(t, "b", map[string][]string{"windows.aumid": {"Example.App"}, "windows.executablePath": {`C:\APP.EXE`}})
	acNoErr(t, f.selectApp(f.agent, f.client, "runtime", runtime))
	acCount(t, "answers", f.answer.count(), 1)
	acCount(t, "grants", len(f.grants()), 0)
	next := f.createAgent("attribute-new-session")
	acNoErr(t, f.selectApp(next.Agent, f.newClient(), acHandle, runtime))
	acCount(t, "answers", f.answer.count(), 2)
	acCount(t, "grants", len(f.grants()), 0)
}

func TestApplicationAccessDoesNotEquateValuesOfDifferentAttributesOrNames(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, acAlias(t, "a", map[string][]string{"windows.aumid": {"same-text"}})))
	acNoErr(t, f.selectApp(f.agent, f.client, "other", acAlias(t, "b", map[string][]string{"other.attribute": {"same-text"}})))
	acNoErr(t, f.selectApp(f.agent, f.client, "empty", acAlias(t, "c", map[string][]string{})))
	acCount(t, "answers", f.answer.count(), 3)
	base := map[string]any{"id": string(acID("a")), "name": "Test application", "executablePath": acExecutablePath, "persistable": true}
	for _, attributes := range []map[string]any{{"windows.aumid": []any{""}}, {"cua.id": []any{string(acID("b"))}}} {
		record := map[string]any{"attributes": attributes}
		for k, v := range base {
			record[k] = v
		}
		if _, err := parseApplicationAuthorization(fromPlain(record)); err == nil {
			t.Fatalf("accepted attributes %v", attributes)
		}
	}
}

func TestApplicationAccessRevokesAllGrantsConnectedByALaterObservation(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	first := acAlias(t, "a", map[string][]string{"windows.aumid": {"A"}})
	second := acAlias(t, "b", map[string][]string{"windows.executablePath": {"B"}})
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, first))
	acNoErr(t, f.selectApp(f.agent, f.client, "second", second))
	acNoErr(t, f.selectApp(f.agent, f.client, "bridge", acAlias(t, "c", map[string][]string{"windows.aumid": {"A"}, "windows.executablePath": {"B"}})))
	acCount(t, "answers", f.answer.count(), 2)
	status, err := f.access.Status()
	acNoErr(t, err)
	acCount(t, "allowed", len(status.AllowedApps), 1)
	acNoErr(t, f.access.Revoke(second.ID))
	status, err = f.access.Status()
	acNoErr(t, err)
	acCount(t, "allowed", len(status.AllowedApps), 0)
	_, err = f.run(f.client, acHandle, "read")
	acRejects(t, err, "APP_ACCESS_REVOKED")
	_, err = f.run(f.client, "second", "read")
	acRejects(t, err, "APP_ACCESS_REVOKED")
}

func TestApplicationAccessRevokesARecordConnectedAfterRevocationComputedItsGroup(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	first := acAlias(t, "a", map[string][]string{"windows.aumid": {"A"}})
	second := acAlias(t, "b", map[string][]string{"windows.executablePath": {"B"}})
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, first))
	acNoErr(t, f.selectApp(f.agent, f.client, "second", second))
	fired := false
	f.setApplicationHook(func(_ CuaApplicationId, signal context.Context) error {
		if fired {
			return nil
		}
		fired = true
		_, err := withState(f.store, signal, func(tx *PermissionTransaction) (struct{}, error) {
			app, _ := tx.State.Applications.Get(string(second.ID))
			next := app.clone()
			attributes := newOrderedMap[[]string]()
			if app.Attributes != nil {
				attributes = app.Attributes.Clone()
			}
			attributes.Set("windows.aumid", []string{"A"})
			next.Attributes = attributes
			applications := tx.State.Applications.Clone()
			applications.Set(string(second.ID), next)
			state := tx.State
			state.Applications = applications
			return struct{}{}, tx.Save(state)
		})
		return err
	})
	acNoErr(t, f.access.Revoke(first.ID))
	status, err := f.access.Status()
	acNoErr(t, err)
	acCount(t, "allowed", len(status.AllowedApps), 0)
	_, err = f.run(f.client, "second", "read")
	acRejects(t, err, "APP_ACCESS_REVOKED")
}

func TestApplicationAccessRejectsReselectingARetainedHandleAfterRevocation(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	f.external(t)
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_ACCESS_DENIED")
	acCount(t, "answers", f.answer.count(), 1)
	if !f.client.Disposed() {
		t.Fatal("client not disposed")
	}
}

func TestApplicationAccessQueuesSelectionsSharingAnAttributeBehindOneApproval(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	asked, resolve := f.answer.pending(t)
	first := acAsync(func() error {
		return f.selectApp(f.agent, f.client, acHandle, acAlias(t, "a", map[string][]string{"windows.aumid": {"A"}}))
	})
	acRecv(t, "question", asked)
	second := acAsync(func() error {
		return f.selectApp(f.agent, f.client, "second", acAlias(t, "b", map[string][]string{"windows.aumid": {"A"}}))
	})
	resolve(acAnswer("cua-app-access", acAlways), nil)
	acNoErr(t, acRecv(t, "first", first))
	acNoErr(t, acRecv(t, "second", second))
	acCount(t, "answers", f.answer.count(), 1)
}

func TestApplicationAccessRefusesRawHandleDispatchUntilConsent(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	called := false
	_, err := Run(f.access, f.client, acHandle, acSignal, func(context.Context) (any, error) { called = true; return nil, nil }, nil)
	acRejects(t, err, "APP_ACCESS_REQUIRED")
	if called {
		t.Fatal("dispatch ran")
	}
}

func TestApplicationAccessReusesSavedConsentAcrossVersionsAndRevokesEveryHandle(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	first := acIdentity(t)
	first.IconPath = `C:\versions\one\App.exe`
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, first))
	other := f.createAgent("cua-second-version")
	client := f.newClient()
	updated := first
	updated.Name, updated.ExecutablePath = "Updated name", `C:\versions\two\App.exe`
	acNoErr(t, f.selectApp(other.Agent, client, "other-copy", updated))
	acCount(t, "answers", f.answer.count(), 1)
	grants := f.grants()
	if len(grants) != 1 || grants[0].ID != first.ID || grants[0].ExecutablePath != updated.ExecutablePath {
		t.Fatalf("grants = %s", acJSON(t, grants))
	}
	got, err := f.run(f.client, acHandle, "first")
	acResolves(t, got, err, "first")
	got, err = f.run(client, "other-copy", "second")
	acResolves(t, got, err, "second")
	acNoErr(t, f.access.Revoke(first.ID))
	acCount(t, "grants", len(f.grants()), 0)
	_, err = f.run(f.client, acHandle, "first")
	acRejects(t, err, "APP_ACCESS_REVOKED")
	_, err = f.run(client, "other-copy", "second")
	acRejects(t, err, "APP_ACCESS_REVOKED")
}

func TestApplicationAccessReadsCachedActivityOutsideTheLockAndDiscardsRevokedResults(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	queries := 0
	query := func(context.Context) (string, error) { queries++; return "window activity", nil }
	_, err := ReadCached(f.access, f.client, acHandle, acSignal, query)
	acRejects(t, err, "APP_ACCESS_REQUIRED")
	acCount(t, "queries", queries, 0)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, acIdentity(t)))
	leases := f.applicationCalls()
	f.setApplicationHook(func(CuaApplicationId, context.Context) error { return errors.New("Desktop operation holds the lock") })
	got, err := ReadCached(f.access, f.client, acHandle, acSignal, query)
	acResolves(t, got, err, "window activity")
	_, err = ReadCached(f.access, f.client, acHandle, acSignal, func(context.Context) (string, error) {
		f.external(t)
		return "withheld", nil
	})
	acRejects(t, err, "APP_ACCESS_DENIED")
	if !f.client.Disposed() {
		t.Fatal("client not disposed")
	}
	acCount(t, "leases", f.applicationCalls()-leases, 0)
}

func TestApplicationAccessSavesReusesAndRevokesAnIdentityWithoutExecutablePath(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	identity := acIdentity(t)
	withoutPath := acAuthorization(t, map[string]any{"id": string(identity.ID), "name": identity.Name, "persistable": true})
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, withoutPath))
	options := f.answer.request(0).Questions[0].Options
	if len(options) != 3 || options[2].Label != acAlways {
		t.Fatalf("options = %s", acJSON(t, options))
	}
	acEqual(t, f.grants(), []CuaApplicationGrant{{ID: identity.ID, Name: identity.Name}})
	acNoErr(t, f.selectApp(f.agent, f.client, "another-handle", withoutPath))
	acCount(t, "answers", f.answer.count(), 1)
	got, err := f.run(f.client, "another-handle", "observed")
	acResolves(t, got, err, "observed")
	acNoErr(t, f.access.Revoke(identity.ID))
	_, err = f.run(f.client, "another-handle", "unexpected")
	acRejects(t, err, "")
}

func TestApplicationAccessDescribesFixedApproval(t *testing.T) {
	for _, c := range []struct{ persistable, writable, withIcon, offeredAlways bool }{
		{true, true, true, true}, {false, true, false, false}, {true, false, true, false},
	} {
		t.Run(fmt.Sprintf("%+v", c), func(t *testing.T) {
			f := acSetup(t, acAllowSession, acOptions{readOnly: !c.writable})
			icon := ""
			if c.withIcon {
				icon = "data:image/png;base64,aWNvbg=="
			}
			identity := acIdentity(t)
			identity.Persistable = c.persistable
			acNoErr(t, f.access.Select(f.agent, f.client, acHandle, identity, acSignal, icon))
			question := f.answer.request(0).Questions[0]
			detail := map[string]string{"en": "Once allowed, the agent can view and operate this app for this session.",
				"zh": "允许后，智能体将能在本会话内查看并操作此应用。",
				"ja": "許可すると、エージェントはこのセッション中にこのアプリの内容を確認して操作できます。"}
			if c.offeredAlways {
				detail = map[string]string{"en": "Once allowed, the agent can view and operate this app. You can manage app permissions anytime in plugin settings.",
					"zh": "允许后，智能体将能够查看并操作此应用。你可随时在插件设置中管理应用权限。",
					"ja": "許可すると、エージェントはこのアプリの内容を確認して操作できます。アプリの権限はプラグイン設定からいつでも管理できます。"}
			}
			if question.ID != "cua-app-access" || question.Question != "Allow computer use to launch if needed, read, capture, and control Test application?" ||
				question.Detail == nil || *question.Detail != detail["en"] {
				t.Fatalf("question = %s", acJSON(t, question))
			}
			intent := question.Intent
			if intent.Kind != "approval" || intent.Approve != acAllowSession || intent.Reject != acDeny || intent.Subject.Name != "Test application" {
				t.Fatalf("intent = %s", acJSON(t, intent))
			}
			// toMatchObject: the listed locales are a subset of the display maps.
			acSubset(t, intent.Display.Question, map[string]string{"en": "Allow agent to control this application via computer use?",
				"zh": "允许智能体自动操作此应用吗？", "ja": "エージェントが Computer Use でこのアプリを操作することを許可しますか？"})
			acSubset(t, intent.Display.Detail, detail)
			acSubset(t, intent.Display.Approve, map[string]string{"en": "Allow for this session", "zh": "本会话允许", "ja": "このセッションで許可",
				"es": "Permitir durante esta sesión", "fr": "Autoriser pour cette session", "de": "Für diese Sitzung zulassen",
				"ru": "Разрешить для этого сеанса", "pt": "Permitir nesta sessão"})
			want := []userquestions.AskUserQuestionOption{{Label: acAllowSession}, {Label: acDeny}}
			if c.offeredAlways {
				want = append(want, userquestions.AskUserQuestionOption{Label: acAlways})
			}
			acEqual(t, question.Options, want)
			if c.offeredAlways != (intent.Always != nil && *intent.Always == acAlways) {
				t.Fatalf("always = %v", intent.Always)
			}
			if intent.Subject.Icon != icon {
				t.Fatalf("icon = %q", intent.Subject.Icon)
			}
			acCount(t, "grants", len(f.grants()), 0)
		})
	}
}

func TestApplicationAccessReusesSessionConsentAcrossHandlesWithoutGlobalAccess(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	got, err := f.run(f.client, acHandle, "read")
	acResolves(t, got, err, "read")
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	acCount(t, "answers", f.answer.count(), 1)
	acCount(t, "saves", f.saves(), 0)
	replacement := f.newClient()
	_, err = f.run(replacement, acHandle, "")
	acRejects(t, err, "APP_ACCESS_REQUIRED")
	acNoErr(t, f.selectApp(f.agent, replacement, "fresh-app", identity))
	acNoErr(t, f.selectApp(f.agent, replacement, "restarted-app", identity))
	acCount(t, "answers", f.answer.count(), 1)
	_, err = f.run(f.client, acHandle, "")
	acRejects(t, err, "APP_ACCESS_REQUIRED")
	got, err = f.run(replacement, "restarted-app", "read")
	acResolves(t, got, err, "read")
}

func TestApplicationAccessSharesChoiceAcrossInstallationPathsAndRevokesBothHandles(t *testing.T) {
	for _, choice := range []string{acAllowSession, acAlways} {
		t.Run(choice, func(t *testing.T) {
			f := acSetup(t, choice, acOptions{})
			identity := acIdentity(t)
			copy := identity
			copy.Name, copy.ExecutablePath, copy.IconPath = "Second version", "/Applications/Fixture Beta.app/Contents/MacOS/Fixture", "/Applications/Fixture Beta.app"
			acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
			saved, _ := f.state(t).Applications.Get(string(identity.ID))
			acNoErr(t, f.selectApp(f.agent, f.client, "second-installation", copy))
			acCount(t, "answers", f.answer.count(), 1)
			after, _ := f.state(t).Applications.Get(string(identity.ID))
			acEqual(t, after, saved)
			for _, selected := range []CuaAppHandle{acHandle, "second-installation"} {
				got, err := f.run(f.client, selected, "read")
				acResolves(t, got, err, "read")
			}
			acNoErr(t, f.access.Revoke(identity.ID))
			for _, selected := range []CuaAppHandle{acHandle, "second-installation"} {
				_, err := Run(f.access, f.client, selected, acSignal, func(context.Context) (string, error) {
					t.Fatal("dispatch ran")
					return "", nil
				}, nil)
				acRejects(t, err, "APP_ACCESS_REVOKED")
			}
		})
	}
}

func TestApplicationAccessDoesNotReuseASavedGrantForAnotherIdentityAtThePath(t *testing.T) {
	identity := acIdentity(t)
	grant := acGrantOf(identity)
	f := acSetup(t, acDeny, acOptions{initial: []CuaApplicationGrant{grant}})
	changed := identity
	changed.ID = acID("b")
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, changed), "APP_ACCESS_DENIED")
	acCount(t, "answers", f.answer.count(), 1)
	acEqual(t, f.grants(), []CuaApplicationGrant{grant})
}

func TestApplicationAccessDoesNotRepeatedlyAskAfterDenial(t *testing.T) {
	f := acSetup(t, acDeny, acOptions{})
	identity := acIdentity(t)
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_ACCESS_DENIED")
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_ACCESS_DENIED")
	acCount(t, "answers", f.answer.count(), 1)
	acCount(t, "grants", len(f.grants()), 0)
}

func TestApplicationAccessTreatsQuestionCancellationAsDenial(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	f.answer.nextAnswer(userquestions.AskUserQuestionAnswer{}, userquestions.NewUserQuestionError("user cancelled", "ASK_CANCELLED", nil))
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_ACCESS_DENIED")
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_ACCESS_DENIED")
	acCount(t, "answers", f.answer.count(), 1)
}

func TestApplicationAccessPreservesAnUnavailableAnswererError(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	f.answer.nextAnswer(userquestions.AskUserQuestionAnswer{}, userquestions.NewUserQuestionError("no answerer", "NO_PROVIDER", nil))
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "no answerer")
	f.answer.nextAnswer(userquestions.AskUserQuestionAnswer{}, errors.New("connection closed"))
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "connection closed")
	acCount(t, "grants", len(f.grants()), 0)
}

func TestApplicationAccessRefusesAForgedAlwaysAllowForANonpersistableApplication(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	identity := acIdentity(t)
	identity.Persistable = false
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_ACCESS_DENIED")
	acCount(t, "saves", f.saves(), 0)
}

func TestApplicationAccessReusesOnlySavedPersistableIdentitiesWhenReplaced(t *testing.T) {
	identity := acIdentity(t)
	f := acSetup(t, acDeny, acOptions{initial: []CuaApplicationGrant{acGrantOf(identity)}})
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	replacement := f.newClient()
	acNoErr(t, f.selectApp(f.agent, replacement, acHandle, identity))
	acCount(t, "answers", f.answer.count(), 0)
	_, err := f.run(f.client, acHandle, "")
	acRejects(t, err, "APP_ACCESS_REQUIRED")
	got, err := f.run(replacement, acHandle, "read")
	acResolves(t, got, err, "read")
	changed := identity
	changed.ID = acID("b")
	acRejects(t, f.selectApp(f.agent, replacement, "second", changed), "APP_ACCESS_DENIED")
}

func TestApplicationAccessDoesNotInterpretIncompleteOrFreeTextAnswersAsConsent(t *testing.T) {
	text := func(s string) *string { return &s }
	for i, answer := range []userquestions.AskUserQuestionAnswer{
		{Answers: []userquestions.AskUserQuestionAnswerItem{}},
		{Answers: []userquestions.AskUserQuestionAnswerItem{{ID: "another-question", Selected: []string{acAllowSession}}}},
		{Answers: []userquestions.AskUserQuestionAnswerItem{{ID: "cua-app-access", Selected: []string{acAllowSession, acDeny}}}},
		{Answers: []userquestions.AskUserQuestionAnswerItem{{ID: "cua-app-access", Selected: []string{}, Custom: text(acAlways)}}},
		{Answers: []userquestions.AskUserQuestionAnswerItem{{ID: "cua-app-access", Selected: []string{acAllowSession}, Custom: text("different scope")}}},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			f := acSetup(t, acAllowSession, acOptions{})
			f.answer.nextAnswer(answer, nil)
			acRejects(t, f.selectApp(f.agent, f.client, acHandle, acIdentity(t)), "APP_ACCESS_DENIED")
		})
	}
}

func TestApplicationAccessKeepsAPersistenceFailureClosed(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	identity := acIdentity(t)
	f.onSave(func([]CuaApplicationGrant, func() error, func([]CuaApplicationGrant, func() error) error) error {
		return errors.New("write refused")
	})
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "write refused")
	_, err := f.run(f.client, acHandle, "")
	acRejects(t, err, "APP_ACCESS_REQUIRED")
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	acCount(t, "grants", len(f.grants()), 1)
}

func TestApplicationAccessMergesAConcurrentlySavedDecision(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	identity := acIdentity(t)
	entered, resolve := f.answer.pending(t)
	selected := acAsync(func() error { return f.selectApp(f.agent, f.client, acHandle, identity) })
	acRecv(t, "question", entered)
	f.external(t, CuaApplicationGrant{ID: identity.ID, Name: "Old label", ExecutablePath: "/old"})
	resolve(acAnswer("cua-app-access", acAlways), nil)
	acNoErr(t, acRecv(t, "selection", selected))
	acEqual(t, f.grants(), []CuaApplicationGrant{acGrantOf(identity)})
}

func TestApplicationAccessRejectsALongTermChoiceWhenStorageBecomesUnavailable(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	f.answer.next(func(userquestions.AskUserQuestionRequestEvent) (userquestions.AskUserQuestionAnswer, error) {
		f.setWritable(false)
		return acAnswer("cua-app-access", acAlways), nil
	})
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, acIdentity(t)), "APP_ACCESS_DENIED")
	acCount(t, "saves", f.saves(), 0)
}

func TestApplicationAccessSerializesDuplicateQuestionsAndRejectsWaitersAfterDenial(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	entered, resolve := f.answer.pending(t)
	first := acAsync(func() error { return f.selectApp(f.agent, f.client, acHandle, identity) })
	acRecv(t, "question", entered)
	second := acAsync(func() error { return f.selectApp(f.agent, f.client, acHandle, identity) })
	resolve(acAnswer("cua-app-access", acDeny), nil)
	acRejects(t, acRecv(t, "first", first), "APP_ACCESS_DENIED")
	acRejects(t, acRecv(t, "second", second), "APP_ACCESS_DENIED")
	acCount(t, "answers", f.answer.count(), 1)
	_, err := f.run(f.client, acHandle, "leaked access")
	acRejects(t, err, "APP_ACCESS_REQUIRED")
}

func TestApplicationAccessReusesOneAcceptedQuestionForDuplicateSelections(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	entered, resolve := f.answer.pending(t)
	first := acAsync(func() error { return f.selectApp(f.agent, f.client, acHandle, identity) })
	acRecv(t, "question", entered)
	second := acAsync(func() error { return f.selectApp(f.agent, f.client, "another-handle", identity) })
	resolve(acAnswer("cua-app-access", acAllowSession), nil)
	acNoErr(t, acRecv(t, "first", first))
	acNoErr(t, acRecv(t, "second", second))
	acCount(t, "answers", f.answer.count(), 1)
	got, err := f.run(f.client, acHandle, "allowed")
	acResolves(t, got, err, "allowed")
}

func TestApplicationAccessReportsDelegatedApprovalAsAMainTaskAction(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	f.answer.nextAnswer(userquestions.AskUserQuestionAnswer{}, userquestions.NewUserQuestionError("ask_user_question is unavailable", "DELEGATED_CALLER", nil))
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, acIdentity(t)), "APP_APPROVAL_UNAVAILABLE")
	acCount(t, "grants", len(f.grants()), 0)
}

func TestApplicationAccessKeepsAnotherTaskAllowedWhenANewTaskDenies(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	owner := f.createAgent("cua-task-denial")
	client := f.newClient()
	f.answer.nextAnswer(acAnswer("cua-app-access", acDeny), nil)
	acRejects(t, f.selectApp(owner.Agent, client, acHandle, identity), "APP_ACCESS_DENIED")
	if f.client.Disposed() {
		t.Fatal("other task's client disposed")
	}
	got, err := f.run(f.client, acHandle, "still allowed")
	acResolves(t, got, err, "still allowed")
}

func TestApplicationAccessEnforcesARemovedSavedGrantFromFreshStorage(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, acIdentity(t)))
	f.external(t)
	_, err := Run(f.access, f.client, acHandle, acSignal, func(context.Context) (string, error) {
		t.Fatal("dispatch ran")
		return "unauthorized input", nil
	}, nil)
	acRejects(t, err, "APP_ACCESS_REVOKED")
	if !f.client.Disposed() {
		t.Fatal("client not disposed")
	}
}

// acCancellable is the DSH dispatch that rejects 'native cancelled' when its
// operation signal aborts.
func acCancellable(entered chan<- struct{}) func(context.Context) (any, error) {
	return func(signal context.Context) (any, error) {
		close(entered)
		<-signal.Done()
		return nil, errors.New("native cancelled")
	}
}

func TestApplicationAccessCancelsNativeWorkWhenSavedConsentIsRevoked(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	entered := make(chan struct{})
	pending := acAsync(func() error {
		_, err := Run(f.access, f.client, acHandle, acSignal, acCancellable(entered), nil)
		return err
	})
	acRecv(t, "dispatch", entered)
	acNoErr(t, f.access.Revoke(identity.ID))
	acRejects(t, acRecv(t, "operation", pending), "APP_ACCESS_DENIED")
	if !f.client.Disposed() {
		t.Fatal("client not disposed")
	}
	_, err := f.run(f.client, acHandle, "")
	acRejects(t, err, "APP_ACCESS_REVOKED")
	f.external(t, acGrantOf(identity))
	replacement := f.newClient()
	acNoErr(t, f.selectApp(f.agent, replacement, acHandle, identity))
	_, err = f.run(f.client, acHandle, "")
	acRejects(t, err, "APP_ACCESS_REQUIRED")
	got, err := f.run(replacement, acHandle, "fresh")
	acResolves(t, got, err, "fresh")
	f.access.Forget(f.agent)
	_, err = f.run(replacement, acHandle, "")
	acRejects(t, err, "APP_ACCESS_REQUIRED")
}

func TestApplicationAccessFailsClosedWithoutAHumanAnswerer(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{readOnly: true, noQuestions: true})
	identity := acIdentity(t)
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_APPROVAL_UNAVAILABLE")
	acMountQuestions(t, f.ctx)
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, identity), "APP_ACCESS_DENIED")
	acCount(t, "saves", f.saves(), 0)
}

func TestApplicationAccessRejectsAnAnswerForAHelperThatExitsDuringTheQuestion(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	entered, resolve := f.answer.pending(t)
	selected := acAsync(func() error { return f.selectApp(f.agent, f.client, acHandle, acIdentity(t)) })
	acRecv(t, "question", entered)
	f.client.Invalidate()
	resolve(acAnswer("cua-app-access", acAllowSession), nil)
	acRejects(t, acRecv(t, "selection", selected), "NATIVE_CLOSED")
}

func TestApplicationAccessRefusesClosedHelpersAndForgetsOneTaskOnly(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	owner := f.createAgent("other-consented-task")
	other := f.newClient()
	acNoErr(t, f.selectApp(owner.Agent, other, acHandle, identity))
	f.access.Forget(f.agent)
	got, err := f.run(other, acHandle, "kept")
	acResolves(t, got, err, "kept")
	other.Invalidate()
	_, err = f.run(other, acHandle, "")
	acRejects(t, err, "NATIVE_CLOSED")
	acRejects(t, f.selectApp(owner.Agent, other, acHandle, identity), "NATIVE_CLOSED")
}

func TestApplicationAccessKeepsAnActiveOperationWhenAnotherTaskDenies(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	pending := acAsync(func() error {
		_, err := Run(f.access, f.client, acHandle, acSignal, func(signal context.Context) (any, error) {
			entered <- signal
			<-release
			return nil, nil
		}, nil)
		return err
	})
	operationSignal := acRecv(t, "dispatch", entered)
	owner := f.createAgent("denying-task")
	other := f.newClient()
	f.answer.nextAnswer(acAnswer("cua-app-access", acDeny), nil)
	acRejects(t, f.selectApp(owner.Agent, other, acHandle, identity), "APP_ACCESS_DENIED")
	if operationSignal.Err() != nil {
		t.Fatal("operation aborted")
	}
	close(release)
	acNoErr(t, acRecv(t, "operation", pending))
}

func TestApplicationAccessRetainsChoiceWhenTheSameSessionGetsANewAgent(t *testing.T) {
	for _, choice := range []string{acAllowSession, acDeny} {
		t.Run(choice, func(t *testing.T) {
			f := acSetup(t, choice, acOptions{})
			identity := acIdentity(t)
			err := f.selectApp(f.agent, f.client, acHandle, identity)
			if choice == acDeny {
				acRejects(t, err, "APP_ACCESS_DENIED")
			} else {
				acNoErr(t, err)
			}
			acNoErr(t, f.owner.Dispose())
			f.access.Forget(f.agent)
			owner := f.createAgent(string(f.agent.ID()))
			client := f.newClient()
			err = f.selectApp(owner.Agent, client, acHandle, identity)
			if choice == acDeny {
				acRejects(t, err, "APP_ACCESS_DENIED")
			} else {
				acNoErr(t, err)
				got, err := f.run(client, acHandle, "resumed")
				acResolves(t, got, err, "resumed")
			}
			acCount(t, "answers", f.answer.count(), 1)
		})
	}
}

func TestApplicationAccessAsksSeparatelyForAnotherSessionAndAChangedIdentity(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	owner := f.createAgent("separate-session")
	acNoErr(t, f.selectApp(owner.Agent, f.newClient(), acHandle, identity))
	acCount(t, "answers", f.answer.count(), 2)
	changed := identity
	changed.ID = acID("b")
	acNoErr(t, f.selectApp(f.agent, f.client, "changed-app", changed))
	acCount(t, "answers", f.answer.count(), 3)
}

func TestApplicationAccessRevokesSessionConsentAfterItsAgentAndConnectionAreReleased(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	f.access.Forget(f.agent)
	acNoErr(t, f.access.Revoke(identity.ID))
	replacement := f.newClient()
	acRejects(t, f.selectApp(f.agent, replacement, acHandle, identity), "APP_ACCESS_DENIED")
	acCount(t, "answers", f.answer.count(), 1)
	acNoErr(t, f.access.RetryApproval(identity.ID))
	acNoErr(t, f.selectApp(f.agent, replacement, acHandle, identity))
	acCount(t, "answers", f.answer.count(), 2)
}

func TestApplicationAccessRetainsConversationConsentWhenRecreatedOverTheSameStore(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	f.access.Dispose()
	access, err := NewApplicationAccess(f.ctx, f.store)
	acNoErr(t, err)
	acNoErr(t, access.Select(f.agent, f.newClient(), acHandle, identity, acSignal, ""))
	acCount(t, "answers", f.answer.count(), 1)
}

func TestApplicationAccessRestoresChoiceAfterACompleteContextRestart(t *testing.T) {
	identity := acIdentity(t)
	for _, scenario := range []struct {
		choice              string
		first, second, last ApplicationAuthorization
	}{
		{acAllowSession, identity, identity, identity},
		{acAlways, acAlias(t, "a", map[string][]string{"windows.aumid": {"A"}}),
			acAlias(t, "b", map[string][]string{"windows.aumid": {"A"}, "windows.executablePath": {"B"}}),
			acAlias(t, "c", map[string][]string{"windows.executablePath": {"B"}})},
	} {
		t.Run(scenario.choice, func(t *testing.T) {
			r := newACStorageRoot(t)
			open := func() *acFixture {
				ctx := acRoot(t)
				r.mount(t, ctx, r.directory)
				return acCompose(t, ctx, scenario.choice, acOptions{}, NewCuaPermissionStore(ctx, nil, 1000))
			}
			first := open()
			acNoErr(t, first.selectApp(first.agent, first.client, acHandle, scenario.first))
			acNoErr(t, first.selectApp(first.agent, first.client, "second", scenario.second))
			acCount(t, "answers", first.answer.count(), 1)
			acMust(t, first.ctx.DisposeAll())
			restored := open()
			acNoErr(t, restored.selectApp(restored.agent, restored.client, acHandle, scenario.last))
			acCount(t, "restored answers", restored.answer.count(), 0)
			got, err := restored.run(restored.client, acHandle, "read")
			acResolves(t, got, err, "read")
			other := restored.createAgent("another-conversation")
			acNoErr(t, restored.selectApp(other.Agent, restored.newClient(), acHandle, scenario.last))
			always := scenario.choice == acAlways
			want := 1
			if always {
				want = 0
			}
			acCount(t, "restored answers", restored.answer.count(), want)
			status, err := restored.access.Status()
			acNoErr(t, err)
			acCount(t, "allowed", len(status.AllowedApps), 1-want)
			acNoErr(t, restored.access.Revoke(scenario.first.ID))
			afterRevoke := open()
			conversation := afterRevoke.createAgent("after-restart-and-revoke")
			acNoErr(t, afterRevoke.selectApp(conversation.Agent, afterRevoke.client, acHandle, scenario.last))
			acCount(t, "answers after revoke", afterRevoke.answer.count(), 1)
		})
	}
}

func TestApplicationAccessRevokesAnUnselectedApplicationAndClearsOnlyRefusals(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	identity := acIdentity(t)
	acNoErr(t, f.access.Revoke(identity.ID))
	acNoErr(t, f.access.RetryApproval(identity.ID))
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, identity))
	owner := f.createAgent("refused-conversation")
	f.answer.nextAnswer(acAnswer("cua-app-access", acDeny), nil)
	acRejects(t, f.selectApp(owner.Agent, f.newClient(), acHandle, identity), "APP_ACCESS_DENIED")
	acNoErr(t, f.access.RetryApproval(identity.ID))
	got, err := f.run(f.client, acHandle, "still allowed")
	acResolves(t, got, err, "still allowed")
	acNoErr(t, f.selectApp(owner.Agent, f.newClient(), acHandle, identity))
	acCount(t, "answers", f.answer.count(), 3)
}

func TestApplicationAccessRejectsADelayedAnswerAfterAnotherWriterChangesState(t *testing.T) {
	for _, change := range []string{"revoked", "session revision"} {
		t.Run(change, func(t *testing.T) {
			f := acSetup(t, acAllowSession, acOptions{})
			identity := acIdentity(t)
			entered, resolve := f.answer.pending(t)
			pending := acAsync(func() error { return f.selectApp(f.agent, f.client, acHandle, identity) })
			acRecv(t, "question", entered)
			app := ApplicationPermission{Sessions: newOrderedMap[sessionDecision]()}
			if change == "revoked" {
				app.Revoked = 1
			} else {
				app.Sessions.Set(string(f.agent.ID()), sessionDecision{Identity: acGrantOf(identity), Decision: "deny", Revision: 1})
			}
			applications := newOrderedMap[ApplicationPermission]()
			applications.Set(string(identity.ID), app)
			f.replace(t, PermissionState{Migrated: true, Applications: applications})
			resolve(acAnswer("cua-app-access", acAllowSession), nil)
			acRejects(t, acRecv(t, "selection", pending), "APP_ACCESS_REVOKED")
			_, err := Run(f.access, f.client, acHandle, acSignal, func(context.Context) (any, error) {
				t.Fatal("dispatch ran")
				return nil, nil
			}, nil)
			acRejects(t, err, "APP_ACCESS_REQUIRED")
		})
	}
}

func TestApplicationAccessDoesNotStoreACancellationAfterDisposalStarts(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	entered, resolve := f.answer.pending(t)
	pending := acAsync(func() error { return f.selectApp(f.agent, f.client, acHandle, acIdentity(t)) })
	acRecv(t, "question", entered)
	closing := acAsync(func() error { f.access.Dispose(); return nil })
	acWaitFor(t, "disposal start", f.access.lifetime.aborted)
	resolve(userquestions.AskUserQuestionAnswer{}, userquestions.NewUserQuestionError("provider stopped", "ASK_CANCELLED", nil))
	acRejects(t, acRecv(t, "selection", pending), "")
	acRecv(t, "disposal", closing)
	acCount(t, "applications", f.state(t).Applications.Len(), 0)
}

func TestApplicationAccessRejectsPersistentConsentWhenCapabilityDisappearsBeforeCommit(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	f.beforeState(2, func() { f.setWritable(false) })
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, acIdentity(t)), "APP_ACCESS_DENIED")
	acCount(t, "grants", len(f.grants()), 0)
}

func TestApplicationAccessDoesNotAttachAHandleThatClosesWhileItsGrantCommits(t *testing.T) {
	f := acSetup(t, acAlways, acOptions{})
	f.onSave(func(grants []CuaApplicationGrant, commit func() error, original func([]CuaApplicationGrant, func() error) error) error {
		if err := original(grants, commit); err != nil {
			return err
		}
		f.client.Invalidate()
		return nil
	})
	acRejects(t, f.selectApp(f.agent, f.client, acHandle, acIdentity(t)), "NATIVE_CLOSED")
	_, err := f.run(f.client, acHandle, "")
	acRejects(t, err, "APP_ACCESS_REQUIRED")
}

func TestApplicationAccessDeniesExistingHandlesWhenTheStoredRecordIsRemoved(t *testing.T) {
	f := acSetup(t, acAllowSession, acOptions{})
	acNoErr(t, f.selectApp(f.agent, f.client, acHandle, acIdentity(t)))
	f.replace(t, PermissionState{Migrated: true, Applications: newOrderedMap[ApplicationPermission]()})
	_, err := Run(f.access, f.client, acHandle, acSignal, func(context.Context) (any, error) {
		t.Fatal("dispatch ran")
		return nil, nil
	}, nil)
	acRejects(t, err, "APP_ACCESS_REVOKED")
}
