//go:build !linux

// Go-only: pipe occupancy is not observable here; quiesce falls back to a
// short settling delay.

package ptcruntimenode

import "os"

func pipeAvailable(*os.File) (int, bool) { return 0, false }
