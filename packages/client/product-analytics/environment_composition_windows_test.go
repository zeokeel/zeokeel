//go:build windows

// The Linux readings compared by the composition test come from /proc and
// unix.Sysinfo; other platforms report these facts from their own sources,
// which have their own specs.

package productanalytics

func independentSystemReadings() map[string]float64 { return map[string]float64{} }
