package fsmode

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A mode the platform cannot express is reported as unsupported, so a caller
// can keep going instead of failing the whole operation.
func TestRestrictToleratesAPlatformWithoutPOSIXModes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Restrict(path, 0o700); err != nil {
		t.Fatalf("Restrict: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("mode = %o, want 700", info.Mode().Perm())
		}
	}
}

func TestChmodReportsUnsupportedOnWindows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := Chmod(path, 0o400)
	if runtime.GOOS == "windows" {
		if !IsUnsupported(err) {
			t.Fatalf("err = %v, want unsupported", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("Chmod: %v", err)
	}
}

// MakeReadOnly is the intent both platforms can express.
func TestMakeReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MakeReadOnly(path); err != nil {
		t.Fatalf("MakeReadOnly: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o200 != 0 {
		t.Fatalf("mode = %o, want owner write cleared", info.Mode().Perm())
	}
}
