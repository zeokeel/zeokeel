// Ports DSH packages/host/directory-picker/tests/seam.spec.ts.

package directorypicker

import (
	"context"
	"errors"
	"strings"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"
)

type stubNative struct{}

func (stubNative) Kind() string                          { return KindNative }
func (stubNative) Pick(context.Context) (*string, error) { return nil, nil }

type stubPicker struct{ capability Capability }

func (s *stubPicker) Capability() Capability { return s.capability }

type stubPlugin struct{ picker *stubPicker }

func (stubPlugin) Name() string { return "StubPicker" }
func (p stubPlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	return Provide(ctx, p.picker)
}

func TestRegistersAsDirectoryPickerAndLeavesWithItsFiber(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	picker := &stubPicker{capability: stubNative{}}
	fiber, err := root.Plugin(stubPlugin{picker: picker}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := fiber.AwaitSettled(); err != nil {
		t.Fatal(err)
	}
	got, ok := root.Get(Key)
	if !ok || got != DirectoryPicker(picker) || got.Capability().Kind() != KindNative {
		t.Fatal("directoryPicker not provided")
	}
	if err := fiber.Dispose(); err != nil {
		t.Fatal(err)
	}
	if _, ok := root.Get(Key); ok {
		t.Fatal("directoryPicker survived disposal")
	}
}

func TestCarriesTheBusinessCodeAndSubjectPath(t *testing.T) {
	var failure error = NewDirectoryPickerError(CodeDirectoryExists, "/home/u/x", "/home/u/x already exists")
	var typed *DirectoryPickerError
	if !errors.As(failure, &typed) || typed.ErrorName() != "DirectoryPickerError" || typed.Code != "directory-exists" || typed.Path != "/home/u/x" || !strings.Contains(failure.Error(), "already exists") {
		t.Fatalf("%+v", typed)
	}
}
