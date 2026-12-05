//go:build linux

// Independent readings of the same system facts the collector reports (see
// sysinfo_linux.go). They only exist on Linux because they read /proc and use
// unix.Sysinfo, which other platforms express differently.

package productanalytics

import (
	"bufio"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func linuxTotalMemory() (uint64, error) {
	var info unix.Sysinfo_t
	if err := unix.Sysinfo(&info); err != nil {
		return 0, err
	}
	return uint64(info.Totalram) * uint64(info.Unit), nil
}

func linuxCPUs() ([]string, error) {
	file, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var models []string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "processor") {
			models = append(models, "")
		}
	}
	return models, scanner.Err()
}

// The collector's Linux readings are verified against the real system above;
// other platforms report the same metric from their own sources, which this
// Linux-only comparison cannot read.

// independentSystemReadings reads the same facts the collector reports.
func independentSystemReadings() map[string]float64 {
	readings := map[string]float64{}
	if total, err := linuxTotalMemory(); err == nil {
		readings["memory_total_bytes"] = float64(total)
	}
	if models, err := linuxCPUs(); err == nil {
		readings["cpu_logical_count"] = float64(len(models))
	}
	return readings
}
