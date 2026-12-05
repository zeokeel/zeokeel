// Port of tests/agent.host.spec.ts (ten cases; six portable here). The
// resume-race cases replace `agents.resume` with a stand-in, which the Go
// controller reaches only through the real Agent registry; the cases kept here
// are the identity, cwd, resume-failure and creation boundaries.

package sessioncontroller

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
)

func TestCwdConflictsDescribeTheRecordedDirectory(t *testing.T) {
	// agent.host.spec.ts "describes cwd conflicts with and without a recorded
	// cwd".
	missing := (&ApiSessionCwdConflict{SessionID: "missing-cwd", RequestedCwd: "/wanted"}).Error()
	if !strings.Contains(missing, "records no cwd") {
		t.Fatalf("message = %q", missing)
	}
	wrong := (&ApiSessionCwdConflict{SessionID: "wrong-cwd", RequestedCwd: "/wanted", ExistingCwd: "/existing"}).Error()
	if !strings.Contains(wrong, `belongs to "/existing"`) {
		t.Fatalf("message = %q", wrong)
	}
}

func TestResolveObservedAgentRejectsAHeaderWithoutCwd(t *testing.T) {
	// agent.host.spec.ts "resumes directly from a retained observation and
	// rejects an invalid observed header" (the invalid-header half).
	h := newTestHost(t, Options{})
	observation := &sessionquery.SessionObservation{Source: "prepared", Cursor: -1}
	observation.Header = session.SessionHeader{
		Version: session.SessionFormatVersion, ID: "observed-without-cwd", CreatedAt: 1,
	}
	result := h.controller.agents.ResolveObservedAgent(observation)
	if result.Error == nil || result.Error.Code != "session/not-found" {
		t.Fatalf("result = %+v", result)
	}
}

func TestResolveAgentReportsAMissingIdentity(t *testing.T) {
	// agent.host.spec.ts "reports not-found and ordinary resume failures without
	// fabricating an Agent" (the not-found half).
	h := newTestHost(t, Options{})
	result := h.controller.agents.ResolveAgent("missing")
	if result.Error == nil || result.Error.Code != "session/not-found" {
		t.Fatalf("result = %+v", result)
	}
}

func TestResolveAgentReportsAResumeFailure(t *testing.T) {
	// agent.host.spec.ts "retains resume diagnostics without a persistence
	// service".
	h := newTestHost(t, Options{})
	h.createSession(t, "memory-only-resume", &session.SessionHeaderMeta{Cwd: "/workspace"})
	result := h.controller.agents.ResolveAgent("memory-only-resume")
	if result.Error == nil || result.Error.Code != "gateway/internal" {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Error.Message, "resume failed for session") {
		t.Fatalf("message = %q", result.Error.Message)
	}
}

func TestPresetForObservationRequiresProjections(t *testing.T) {
	// agent.host.spec.ts "requires projected observations before activation".
	h := newTestHost(t, Options{})
	observation := &sessionquery.SessionObservation{Source: "prepared", Cursor: -1}
	observation.Header = session.SessionHeader{
		Version: session.SessionFormatVersion, ID: "unprojected-observation", CreatedAt: 1, Cwd: "/workspace",
	}
	if _, err := h.controller.agents.PresetForObservation(observation); err == nil ||
		!strings.Contains(err.Error(), "requires a projected Session observation") {
		t.Fatalf("error = %v", err)
	}
}

func TestCreateSessionSurfacesDirectoryCreationFailure(t *testing.T) {
	// agent.host.spec.ts "surfaces directory creation failure".
	h := newTestHost(t, Options{})
	parent := t.TempDir()
	file := filepath.Join(parent, "file")
	if err := os.WriteFile(file, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := h.controller.agents.CreateSession(ApiSessionCreateRequest{
		Cwd: filepath.Join(file, "child"), Reusable: func(session.SessionID) bool { return true },
	})
	if err == nil || !strings.Contains(err.Error(), "failed to ensure project directory") {
		t.Fatalf("error = %v", err)
	}
}
