// Port of DSH packages/client/product-analytics/src/environment.ts.
//
// Static Desktop environment fields, independent of account and credential
// availability.

package productanalytics

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// EnvironmentAttributes are the approved scalar attributes; missing fields
// carry fixed reasons. Optional fields are nil when absent.
type EnvironmentAttributes struct {
	// OSName is the platform name: windows, macos, or the unsupported Node platform.
	OSName string `json:"os_name"`
	// OSVersion is the legacy platform and kernel release string.
	OSVersion *string `json:"os_version,omitempty"`
	// OSVersionFull is the Windows major.minor.build.revision or macOS product version.
	OSVersionFull *string `json:"os_version_full,omitempty"`
	// OSBuild is the Windows build or macOS product build.
	OSBuild *string `json:"os_build,omitempty"`
	// OSArch is the native system architecture, independent of process emulation.
	OSArch *string `json:"os_arch,omitempty"`
	// AppArch is the architecture of the running application binary.
	AppArch string `json:"app_arch"`
	// CPUModel is the model reported by the first logical processor.
	CPUModel *string `json:"cpu_model,omitempty"`
	// CPULogicalCount is the system-reported logical processor count.
	CPULogicalCount *int64 `json:"cpu_logical_count,omitempty"`
	// CPUPhysicalCoreCount is the total physical cores across CPU sockets.
	CPUPhysicalCoreCount *int64 `json:"cpu_physical_core_count,omitempty"`
	// MemoryTotalBytes is the total physical memory in bytes.
	MemoryTotalBytes *int64 `json:"memory_total_bytes,omitempty"`
	// MissingFields lists only failed fields, with no raw commands, output, or errors.
	MissingFields map[string]MissingReason `json:"missing_fields"`
}

// metadata is the attribute list without missing_fields, in DSH key order.
func (e EnvironmentAttributes) metadata() [][2]any {
	out := [][2]any{{"os_name", e.OSName}}
	add := func(key string, value any, present bool) {
		if present {
			out = append(out, [2]any{key, value})
		}
	}
	str := func(key string, v *string) {
		if v != nil {
			add(key, *v, true)
		}
	}
	num := func(key string, v *int64) {
		if v != nil {
			add(key, *v, true)
		}
	}
	str("os_version", e.OSVersion)
	str("os_version_full", e.OSVersionFull)
	str("os_build", e.OSBuild)
	str("os_arch", e.OSArch)
	out = append(out, [2]any{"app_arch", e.AppArch})
	str("cpu_model", e.CPUModel)
	num("cpu_logical_count", e.CPULogicalCount)
	num("cpu_physical_core_count", e.CPUPhysicalCoreCount)
	num("memory_total_bytes", e.MemoryTotalBytes)
	return out
}

// missingList is `field=reason` pairs sorted by field and joined with commas.
func (e EnvironmentAttributes) missingList() string {
	keys := make([]string, 0, len(e.MissingFields))
	for key := range e.MissingFields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, key := range keys {
		parts[i] = key + "=" + string(e.MissingFields[key])
	}
	return strings.Join(parts, ",")
}

// environmentHost is the operating-system surface collectEnvironment reads
// (DSH `node:os`, `process`, and `queryEnvironment`); tests replace it.
type environmentHost struct {
	platform func() string
	release  func() (string, error)
	totalmem func() (uint64, error)
	cpus     func() ([]string, error)
	getenv   func(string) string
	arch     string
	query    func(command string, args []string, options QueryOptions) QueryResult
}

// nodePlatform is Node's `process.platform` for this build.
func nodePlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// nodeArch is Node's `process.arch` for this build.
func nodeArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	case "ppc64le":
		return "ppc64"
	}
	return runtime.GOARCH
}

var defaultHost = environmentHost{
	platform: nodePlatform, release: osRelease, totalmem: totalMemory, cpus: cpuModels,
	getenv: os.Getenv, arch: nodeArch(), query: QueryEnvironment,
}

const versionQuery = `
$ErrorActionPreference = 'Stop'
$r = Get-Item -LiteralPath 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion'
@{ major = $r.GetValue('CurrentMajorVersionNumber'); minor = $r.GetValue('CurrentMinorVersionNumber'); build = $r.GetValue('CurrentBuildNumber'); revision = $r.GetValue('UBR') } | ConvertTo-Json -Compress
`

const cpuQuery = `
$ErrorActionPreference = 'Stop'
ConvertTo-Json -Compress -InputObject @(Get-CimInstance -ClassName Win32_Processor -Property NumberOfCores,Architecture | ForEach-Object { @{ cores = $_.NumberOfCores; architecture = $_.Architecture } })
`

// encodedCommand is `Buffer.from(script, 'utf16le').toString('base64')`.
func encodedCommand(script string) string {
	units := utf16.Encode([]rune(script))
	data := make([]byte, 2*len(units))
	for i, unit := range units {
		binary.LittleEndian.PutUint16(data[2*i:], unit)
	}
	return base64.StdEncoding.EncodeToString(data)
}

var (
	digitsPattern     = regexp.MustCompile(`^\d+$`)
	macVersionPattern = regexp.MustCompile(`^(\d+(?:\.\d+){1,2})(?: (\([a-z]\)))?$`)
	macExtraPattern   = regexp.MustCompile(`^\([a-z]\)$`)
	macBuildPattern   = regexp.MustCompile(`^\d+[A-Za-z]\d+[a-z]?$`)
)

// CollectEnvironment collects only approved metadata; a failed source leaves
// its dependent fields missing. The snapshot is reused throughout an
// analytics instance, including failed fields.
func CollectEnvironment(options QueryOptions) EnvironmentAttributes {
	return defaultHost.collect(options)
}

func (h environmentHost) collect(options QueryOptions) EnvironmentAttributes {
	hostPlatform := h.platform()
	osName := hostPlatform
	switch hostPlatform {
	case "darwin":
		osName = "macos"
	case "win32":
		osName = "windows"
	}
	fields := EnvironmentAttributes{OSName: osName, AppArch: h.arch, MissingFields: map[string]MissingReason{}}
	missing := func(keys []string, reason MissingReason) {
		for _, key := range keys {
			fields.MissingFields[key] = reason
		}
	}
	readString := func(key string, target **string, source func() (string, error)) {
		value, err := source()
		if err != nil || value == "" {
			missing([]string{key}, ReasonUnavailable)
			return
		}
		*target = &value
	}
	readNumber := func(key string, target **int64, source func() (float64, error)) {
		value, err := source()
		if err != nil || value <= 0 || value != math.Trunc(value) || value > 1<<53-1 {
			missing([]string{key}, ReasonUnavailable)
			return
		}
		n := int64(value)
		*target = &n
	}
	readString("os_version", &fields.OSVersion, func() (string, error) {
		release, err := h.release()
		return hostPlatform + " " + release, err
	})
	readNumber("memory_total_bytes", &fields.MemoryTotalBytes, func() (float64, error) {
		total, err := h.totalmem()
		return float64(total), err
	})
	processors, err := h.cpus()
	if err != nil {
		// CPU metadata is optional; memory and OS collection remain usable.
		processors = nil
	}
	readString("cpu_model", &fields.CPUModel, func() (string, error) {
		if len(processors) == 0 {
			return "", nil
		}
		return strings.TrimSpace(processors[0]), nil
	})
	readNumber("cpu_logical_count", &fields.CPULogicalCount, func() (float64, error) { return float64(len(processors)), nil })

	queried := []string{"os_version_full", "os_build", "os_arch", "cpu_physical_core_count"}
	switch hostPlatform {
	case "win32":
		root := h.getenv("SystemRoot")
		if root == "" {
			missing(queried, ReasonUnavailable)
			return fields
		}
		command := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		query := func(script string) QueryResult {
			return h.query(command, []string{"-NoProfile", "-NonInteractive", "-EncodedCommand", encodedCommand(script)}, options)
		}
		version, cpu := parallel(func() QueryResult { return query(versionQuery) }, func() QueryResult { return query(cpuQuery) })
		h.windowsVersion(&fields, version, missing)
		h.windowsCPU(&fields, cpu, missing, readNumber)
	case "darwin":
		version, cpu := parallel(
			func() QueryResult { return h.query("/usr/bin/sw_vers", []string{}, options) },
			func() QueryResult {
				return h.query("/usr/sbin/sysctl", []string{"-i", "hw.physicalcpu", "hw.optional.arm64"}, options)
			})
		if version.Missing != "" {
			missing([]string{"os_version_full", "os_build"}, version.Missing)
		} else {
			values := lines(version.Stdout)
			product, hasProduct := values["ProductVersion"]
			extra, hasExtra := values["ProductVersionExtra"]
			if extra == "" {
				hasExtra = false
			}
			match := macVersionPattern.FindStringSubmatch(product)
			if hasProduct && match != nil && (!hasExtra || macExtraPattern.MatchString(extra)) &&
				(match[2] == "" || !hasExtra || match[2] == extra) {
				suffix := match[2]
				if suffix == "" && hasExtra {
					suffix = extra
				}
				full := product
				if suffix != "" {
					full = match[1] + " " + suffix
				}
				fields.OSVersionFull = &full
			} else {
				missing([]string{"os_version_full"}, ReasonInvalidValue)
			}
			if build, ok := values["BuildVersion"]; ok && macBuildPattern.MatchString(build) {
				fields.OSBuild = &build
			} else {
				missing([]string{"os_build"}, ReasonInvalidValue)
			}
		}
		if cpu.Missing != "" {
			missing([]string{"os_arch", "cpu_physical_core_count"}, cpu.Missing)
		} else {
			values := lines(cpu.Stdout)
			cores, ok := values["hw.physicalcpu"]
			n, convErr := strconv.ParseFloat(cores, 64)
			if ok && digitsPattern.MatchString(cores) && convErr == nil && n <= 1<<53-1 && n > 0 {
				count := int64(n)
				fields.CPUPhysicalCoreCount = &count
			} else {
				missing([]string{"cpu_physical_core_count"}, ReasonInvalidValue)
			}
			arm, ok := values["hw.optional.arm64"]
			switch {
			case ok && arm == "1":
				fields.OSArch = ptr("arm64")
			case !ok || arm == "0":
				fields.OSArch = ptr("x64")
			default:
				missing([]string{"os_arch"}, ReasonInvalidValue)
			}
		}
	default:
		missing(queried, ReasonUnsupported)
	}
	return fields
}

func ptr[T any](v T) *T { return &v }

func parallel(a, b func() QueryResult) (QueryResult, QueryResult) {
	done := make(chan QueryResult, 1)
	go func() { done <- b() }()
	first := a()
	return first, <-done
}

func (environmentHost) windowsVersion(fields *EnvironmentAttributes, version QueryResult, missing func([]string, MissingReason)) {
	if version.Missing != "" {
		missing([]string{"os_version_full", "os_build"}, version.Missing)
		return
	}
	value, ok := decodeObject(version.Stdout)
	var major, minor, revision *int64
	var build *string
	if ok {
		major, ok = nullableNonNegativeInt(value, "major", ok)
		minor, ok = nullableNonNegativeInt(value, "minor", ok)
		revision, ok = nullableNonNegativeInt(value, "revision", ok)
		build, ok = nullableDigits(value, "build", ok)
	}
	if !ok {
		missing([]string{"os_version_full", "os_build"}, ReasonInvalidValue)
		return
	}
	if build == nil {
		missing([]string{"os_build"}, ReasonUnavailable)
	} else {
		fields.OSBuild = build
	}
	if major == nil || minor == nil || build == nil || revision == nil {
		missing([]string{"os_version_full"}, ReasonUnavailable)
	} else {
		fields.OSVersionFull = ptr(fmt.Sprintf("%d.%d.%s.%d", *major, *minor, *build, *revision))
	}
}

var windowsArchitectures = map[int64]string{0: "ia32", 5: "arm", 9: "x64", 12: "arm64"}

func (environmentHost) windowsCPU(fields *EnvironmentAttributes, cpu QueryResult, missing func([]string, MissingReason), readNumber func(string, **int64, func() (float64, error))) {
	if cpu.Missing != "" {
		missing([]string{"os_arch", "cpu_physical_core_count"}, cpu.Missing)
		return
	}
	var raw any
	list, ok := []any(nil), json.Unmarshal([]byte(cpu.Stdout), &raw) == nil
	if ok {
		list, ok = raw.([]any)
		ok = ok && len(list) >= 1
	}
	type processor struct{ cores, architecture *int64 }
	parsed := make([]processor, 0, len(list))
	for _, item := range list {
		object, isObject := item.(map[string]any)
		if !isObject {
			ok = false
			break
		}
		var p processor
		p.cores, ok = nullableInt(object, "cores", true, func(n int64) bool { return n > 0 })
		if ok {
			p.architecture, ok = nullableInt(object, "architecture", true, func(int64) bool { return true })
		}
		if !ok {
			break
		}
		parsed = append(parsed, p)
	}
	if !ok {
		missing([]string{"os_arch", "cpu_physical_core_count"}, ReasonInvalidValue)
		return
	}
	complete := true
	var sum int64
	for _, p := range parsed {
		if p.cores == nil {
			complete = false
			break
		}
		sum += *p.cores
	}
	if complete {
		readNumber("cpu_physical_core_count", &fields.CPUPhysicalCoreCount, func() (float64, error) { return float64(sum), nil })
	} else {
		missing([]string{"cpu_physical_core_count"}, ReasonUnavailable)
	}
	arch := parsed[0].architecture
	same := arch != nil
	for _, p := range parsed {
		if !same || p.architecture == nil || *p.architecture != *arch {
			same = false
			break
		}
	}
	name, known := "", false
	if same {
		name, known = windowsArchitectures[*arch]
	}
	if !same || !known {
		missing([]string{"os_arch"}, ReasonUnavailable)
	} else {
		fields.OSArch = &name
	}
}

// decodeObject parses command JSON; malformed output supplies no validated metadata.
func decodeObject(stdout string) (map[string]any, bool) {
	var value any
	if json.Unmarshal([]byte(stdout), &value) != nil {
		return nil, false
	}
	object, ok := value.(map[string]any)
	return object, ok
}

// nullableInt validates `z.number().int()<check>.nullable()` (a missing key is invalid).
func nullableInt(object map[string]any, key string, ok bool, check func(int64) bool) (*int64, bool) {
	if !ok {
		return nil, false
	}
	raw, present := object[key]
	if !present {
		return nil, false
	}
	if raw == nil {
		return nil, true
	}
	n, isNumber := raw.(float64)
	if !isNumber || n != math.Trunc(n) || math.Abs(n) > 1<<53-1 || !check(int64(n)) {
		return nil, false
	}
	v := int64(n)
	return &v, true
}

func nullableNonNegativeInt(object map[string]any, key string, ok bool) (*int64, bool) {
	return nullableInt(object, key, ok, func(n int64) bool { return n >= 0 })
}

// nullableDigits validates `z.string().regex(/^\d+$/).nullable()`.
func nullableDigits(object map[string]any, key string, ok bool) (*string, bool) {
	if !ok {
		return nil, false
	}
	raw, present := object[key]
	if !present {
		return nil, false
	}
	if raw == nil {
		return nil, true
	}
	s, isString := raw.(string)
	if !isString || !digitsPattern.MatchString(s) {
		return nil, false
	}
	return &s, true
}

// lines parses `key: value` lines; a line without a colon keys its whole text
// minus the last character, as DSH's `slice(0, -1)` does.
func lines(stdout string) map[string]string {
	out := map[string]string{}
	for _, line := range regexp.MustCompile(`\r?\n`).Split(strings.TrimSpace(stdout), -1) {
		colon := strings.Index(line, ":")
		var key, value string
		if colon < 0 {
			key, value = line[:max(len(line)-1, 0)], line
		} else {
			key, value = line[:colon], line[colon+1:]
		}
		out[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	return out
}
