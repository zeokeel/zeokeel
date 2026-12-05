// Port of DSH packages/host/directory-picker-auto/src/probe.ts.
//
// PATH probe for the native backend's Linux chooser binaries: one boot-time
// sampled fact for the resolver, so an attended Linux host without
// zenity/kdialog keeps the working `browse` interaction.

package directorypickerauto

import (
	"os"
	"path/filepath"
	"strings"
)

// linuxChooserBinaries are the chooser binaries the native backend can drive
// on Linux (zenity, KDialog fallback).
var linuxChooserBinaries = []string{"zenity", "kdialog"}

// CanExecute reports whether the current process may execute candidate: true
// only for an existing executable file (Node `accessSync(X_OK)`).
func CanExecute(candidate string) bool { return canExecute(candidate) }

// HasLinuxChooserBinary scans a PATH value for one of the native backend's
// Linux chooser binaries; empty segments are skipped.
func HasLinuxChooserBinary(pathValue string, isExecutable func(candidate string) bool) bool {
	for _, dir := range strings.Split(pathValue, string(os.PathListSeparator)) {
		if dir == "" {
			continue
		}
		for _, name := range linuxChooserBinaries {
			if isExecutable(filepath.Join(dir, name)) {
				return true
			}
		}
	}
	return false
}
