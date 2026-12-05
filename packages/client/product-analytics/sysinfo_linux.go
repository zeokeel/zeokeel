//go:build linux

// Go-only: Node `os.totalmem()` and `os.cpus()` on Linux.

package productanalytics

import (
	"bufio"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func totalMemory() (uint64, error) {
	var info unix.Sysinfo_t
	if err := unix.Sysinfo(&info); err != nil {
		return 0, err
	}
	return uint64(info.Totalram) * uint64(info.Unit), nil
}

// cpuModels lists one model per logical processor from /proc/cpuinfo.
func cpuModels() ([]string, error) {
	file, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var models []string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), ":")
		if !ok {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch key {
		case "processor":
			models = append(models, "")
		case "model name", "cpu model", "Processor":
			if len(models) > 0 && models[len(models)-1] == "" {
				models[len(models)-1] = value
			}
		}
	}
	return models, scanner.Err()
}
