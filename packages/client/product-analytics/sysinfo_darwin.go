//go:build darwin

// Go-only: Node `os.totalmem()` and `os.cpus()` on macOS.

package productanalytics

import "golang.org/x/sys/unix"

func totalMemory() (uint64, error) { return unix.SysctlUint64("hw.memsize") }

func cpuModels() ([]string, error) {
	model, err := unix.Sysctl("machdep.cpu.brand_string")
	if err != nil {
		return nil, err
	}
	count, err := unix.SysctlUint32("hw.logicalcpu")
	if err != nil {
		return nil, err
	}
	models := make([]string, count)
	for i := range models {
		models[i] = model
	}
	return models, nil
}
