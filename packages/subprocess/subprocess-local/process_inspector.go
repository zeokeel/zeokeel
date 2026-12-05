// Port of DSH packages/subprocess/subprocess-local/src/process-inspector.ts.
//
// Platform process-table inspection for terminal readiness, signals, and
// teardown.

package subprocesslocal

import (
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// ProcessIdentity is a PID plus start identity, preventing teardown
// escalation after PID reuse.
type ProcessIdentity struct {
	Pid     int
	Started string
}

// ProcessSnapshot is one observation of the platform process table, shared
// by every question a single readiness poll or teardown pass asks.
type ProcessSnapshot interface {
	// Complete reports whether the scan omitted no unreadable rows; ok is
	// false when unverified (DSH `complete?: boolean` absent).
	Complete() (complete bool, ok bool)
	// Tree returns the root and its transitive descendants, children first.
	Tree(rootPid int) []ProcessIdentity
	// Session returns observed members of one POSIX session.
	Session(sessionID int) []ProcessIdentity
	// Alive reports whether the exact identity was a non-quiescent process.
	Alive(identity ProcessIdentity) bool
}

// ProcessInspector holds the OS process operations used by one local PTY session.
type ProcessInspector interface {
	// ForegroundPgid returns the terminal's foreground group (ok false when unresolvable).
	ForegroundPgid(shellPid int) (int, bool)
	// IsStdinWaiting reports whether a group member is blocked reading the
	// shell's terminal input.
	IsStdinWaiting(pgid, shellPid int) bool
	// Snapshot reads the process table once.
	Snapshot() (ProcessSnapshot, error)
	// IsAlive reports whether the exact identity is a non-quiescent process right now.
	IsAlive(identity ProcessIdentity) bool
	// SignalGroup delivers a signal to a process group.
	SignalGroup(pgid int, signal subprocess.TerminalSignal) error
	// SignalProcess signals one exact identity, fenced against PID reuse.
	SignalProcess(identity ProcessIdentity, signal subprocess.TerminalSignal) error
}

// FileStatus is the stat subset the Linux stdin check reads.
type FileStatus struct {
	Rdev          uint64
	CharacterFile bool
}

// ProcessInspectorInternals is the testable boundary around filesystem,
// process-table, and signal syscalls.
type ProcessInspectorInternals struct {
	ReadFile func(path string) (string, error)
	ReadDir  func(path string) ([]string, error)
	ReadLink func(path string) (string, error)
	Stat     func(path string) (FileStatus, error)
	// ReadMemory reads length bytes of /proc/<pid>/mem at address (DSH open/read/close).
	ReadMemory func(pid int, address uint64, length int) ([]byte, error)
	Exec       func(file string, args []string) (string, error)
	Kill       func(pid int, signal subprocess.TerminalSignal) error
}

// ProcStat holds the fields used from Linux `/proc/<pid>/stat`.
type ProcStat struct {
	Pid       int
	ParentPid int
	Pgrp      int
	Session   int
	State     string
	TtyDevice int64
	Tpgid     int
	Started   string
}

// ParseProcStat parses the fields used from Linux `/proc/<pid>/stat`,
// including parenthesized comm text; nil for malformed input.
func ParseProcStat(text string) *ProcStat {
	open := strings.Index(text, "(")
	closing := strings.LastIndex(text, ")")
	if open <= 0 || closing <= open {
		return nil
	}
	pid, err := strconv.Atoi(strings.TrimSpace(text[:open]))
	if err != nil {
		return nil
	}
	if closing+2 > len(text) {
		return nil
	}
	rest := strings.Fields(text[closing+2:])
	if len(rest) < 20 {
		return nil
	}
	ints := make([]int64, 5)
	for index := range ints {
		value, err := strconv.ParseInt(rest[index+1], 10, 64)
		if err != nil {
			return nil
		}
		ints[index] = value
	}
	if len(rest[0]) != 1 {
		return nil
	}
	return &ProcStat{
		Pid: pid, ParentPid: int(ints[0]), Pgrp: int(ints[1]), Session: int(ints[2]),
		State: rest[0], TtyDevice: ints[3], Tpgid: int(ints[4]), Started: rest[19],
	}
}

func readLinuxStat(internals ProcessInspectorInternals, pid int) *ProcStat {
	text, err := internals.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return nil
	}
	return ParseProcStat(text)
}

// linuxDeviceNumber: `/proc/<pid>/stat` renders tty_nr as a signed 32-bit
// device number; st_rdev carries the same bits unsigned.
func linuxDeviceNumber(value int64) uint64 { return uint64(uint32(value)) }

// readLinuxTerminalDevice: `/dev/tty` reports the alias device through stat,
// so its owning process's tty_nr is the only comparable terminal identity.
func readLinuxTerminalDevice(internals ProcessInspectorInternals, pid int, ttyDevice int64, tid int) (uint64, bool) {
	terminalDevice := linuxDeviceNumber(ttyDevice)
	if terminalDevice == 0 {
		return 0, false
	}
	path := fmt.Sprintf("/proc/%d/fd/0", pid)
	if tid >= 0 {
		path = fmt.Sprintf("/proc/%d/task/%d/fd/0", pid, tid)
	}
	target, err := internals.ReadLink(path)
	if err != nil {
		return 0, false
	}
	if target == "/dev/tty" {
		return terminalDevice, true
	}
	status, err := internals.Stat(path)
	if err != nil {
		return 0, false
	}
	if status.CharacterFile && uint64(uint32(status.Rdev)) == terminalDevice {
		return terminalDevice, true
	}
	return 0, false
}

// quiescent: zombie and dead states answer "present" but never "running"; a
// table without a state column can only report presence.
func quiescent(state string) bool {
	return state == "Z" || state == "X" || state == "x"
}

var numericEntry = regexp.MustCompile(`^\d+$`)

// LinuxProcessGroupLiveMember finds an executing member of a Linux process
// group: (pid, true) for an executing member, (0, false) with found=true
// when every group entry is zombie/dead (DSH `false`), and found=false when
// the table could not prove either outcome (DSH `undefined`). A
// still-executing knownMember (>0) is returned from its own stat entry.
func LinuxProcessGroupLiveMember(processGroupID, knownMember int, internals ProcessInspectorInternals) (member int, found bool) {
	if knownMember > 0 {
		if known := readLinuxStat(internals, knownMember); known != nil && known.Pgrp == processGroupID && !quiescent(known.State) {
			return knownMember, true
		}
	}
	entries, err := internals.ReadDir("/proc")
	if err != nil {
		return 0, false
	}
	matched := false
	for _, entry := range entries {
		if !numericEntry.MatchString(entry) {
			continue
		}
		pid, _ := strconv.Atoi(entry)
		stat := readLinuxStat(internals, pid)
		if stat == nil || stat.Pgrp != processGroupID {
			continue
		}
		matched = true
		if !quiescent(stat.State) {
			return stat.Pid, true
		}
	}
	return 0, matched
}

func numericEntries(internals ProcessInspectorInternals, path string) ([]int, bool) {
	entries, err := internals.ReadDir(path)
	if err != nil {
		return nil, false
	}
	var out []int
	for _, entry := range entries {
		if numericEntry.MatchString(entry) {
			value, _ := strconv.Atoi(entry)
			out = append(out, value)
		}
	}
	return out, true
}

type syscallInfo struct {
	number int64
	args   []uint64
}

func readSyscall(internals ProcessInspectorInternals, pid, tid int) *syscallInfo {
	raw, err := internals.ReadFile(fmt.Sprintf("/proc/%d/task/%d/syscall", pid, tid))
	if err != nil {
		return nil
	}
	text := strings.TrimSpace(raw)
	if text == "running" || strings.HasPrefix(text, "-1 ") {
		return nil
	}
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return nil
	}
	number, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return nil
	}
	info := &syscallInfo{number: number}
	end := min(len(fields), 7)
	for _, field := range fields[1:end] {
		value, err := strconv.ParseUint(strings.TrimPrefix(field, "0x"), 16, 64)
		// DSH parses arguments as JS Numbers and drops the whole line when any
		// of the six exceeds 2^53-1. Unused argument slots carry stale register
		// values (pwsh's read(0) was seen with 0xffffffffffffff58 in the fourth
		// slot), so that bound loses a real stdin wait. Go parses the full
		// 64-bit value; only an unparsable field rejects the line.
		if err != nil {
			return nil
		}
		info.args = append(info.args, value)
	}
	return info
}

func fdSetHasStdin(internals ProcessInspectorInternals, pid int, address uint64) bool {
	if address == 0 || internals.ReadMemory == nil {
		return false
	}
	memory, err := internals.ReadMemory(pid, address, 8)
	return err == nil && len(memory) > 0 && memory[0]%2 == 1
}

func pollHasStdin(internals ProcessInspectorInternals, pid int, address uint64, count uint64) bool {
	if address == 0 || count == 0 || internals.ReadMemory == nil {
		return false
	}
	memory, err := internals.ReadMemory(pid, address, int(min(count, 1024))*8)
	if err != nil {
		return false
	}
	for offset := 0; offset+8 <= len(memory); offset += 8 {
		if int32(binary.LittleEndian.Uint32(memory[offset:])) == 0 && binary.LittleEndian.Uint16(memory[offset+4:])&0x001 != 0 {
			return true
		}
	}
	return false
}

var epollStdinLine = regexp.MustCompile(`^tfd:\s+0\b`)

func epollHasStdin(internals ProcessInspectorInternals, pid, tid int, epfd uint64) bool {
	text, err := internals.ReadFile(fmt.Sprintf("/proc/%d/task/%d/fdinfo/%d", pid, tid, epfd))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(text, "\n") {
		if epollStdinLine.MatchString(strings.TrimSpace(line)) {
			return true
		}
	}
	return false
}

type syscallTable struct {
	read, selectCall, pselect, poll, ppoll, epollWait, epollPwait int64
}

const noSyscall = -1

var syscallTables = map[string]syscallTable{
	"x64":   {read: 0, selectCall: 23, pselect: 270, poll: 7, ppoll: 271, epollWait: 232, epollPwait: 281},
	"arm64": {read: 63, selectCall: noSyscall, pselect: 72, poll: noSyscall, ppoll: 73, epollWait: noSyscall, epollPwait: 22},
}

// linuxSyscallTables: the kernel ABI's numbers; user-mode emulation can
// expose a supported table different from the process architecture.
func linuxSyscallTables(arch string) []syscallTable {
	primary, ok := syscallTables[arch]
	if !ok {
		return nil
	}
	tables := []syscallTable{primary}
	for _, name := range []string{"x64", "arm64"} {
		if name != arch {
			tables = append(tables, syscallTables[name])
		}
	}
	return tables
}

func syscallWaitsOnStdin(internals ProcessInspectorInternals, pid, tid int, info *syscallInfo, tables []syscallTable) bool {
	arg := func(index int) uint64 {
		if index < len(info.args) {
			return info.args[index]
		}
		return 0
	}
	a0, a1, a2 := arg(0), arg(1), arg(2)
	for _, table := range tables {
		switch info.number {
		case table.read:
			return a0 == 0
		case table.selectCall, table.pselect:
			return a0 >= 1 && fdSetHasStdin(internals, pid, a1)
		case table.poll, table.ppoll:
			return a1 >= 1 && pollHasStdin(internals, pid, a0, a1)
		case table.epollWait, table.epollPwait:
			return a2 >= 1 && epollHasStdin(internals, pid, tid, a0)
		}
	}
	return false
}

// processRow is one process-table row.
type processRow struct {
	ProcessIdentity
	parentPid int
	// session is -1 where the table omits it.
	session int
	// state is "" where the table omits it.
	state string
}

type posixProcessSnapshot struct {
	rows     []processRow
	byPid    map[int]processRow
	complete bool
}

func newPosixSnapshot(rows []processRow, complete bool) *posixProcessSnapshot {
	byPid := make(map[int]processRow, len(rows))
	for _, row := range rows {
		byPid[row.Pid] = row
	}
	return &posixProcessSnapshot{rows: rows, byPid: byPid, complete: complete}
}

func (s *posixProcessSnapshot) Complete() (bool, bool) { return s.complete, true }

func (s *posixProcessSnapshot) Tree(rootPid int) []ProcessIdentity {
	entries := make([]treeEntry, len(s.rows))
	for index, row := range s.rows {
		entries[index] = treeEntry{pid: row.Pid, parentPid: row.parentPid}
	}
	return processTree(entries, rootPid, func(pid int) (string, bool) { return s.byPid[pid].Started, true })
}

func (s *posixProcessSnapshot) Session(sessionID int) []ProcessIdentity {
	var out []ProcessIdentity
	for _, row := range s.rows {
		if row.session == sessionID {
			out = append(out, row.ProcessIdentity)
		}
	}
	return out
}

func (s *posixProcessSnapshot) Alive(identity ProcessIdentity) bool {
	row, ok := s.byPid[identity.Pid]
	return ok && row.Started == identity.Started && !quiescent(row.state)
}

type treeEntry struct{ pid, parentPid int }

// processTree walks a table from one root in children-first order; started
// resolves identities (members without one are skipped, like an unreadable
// row).
func processTree(entries []treeEntry, rootPid int, started func(pid int) (string, bool)) []ProcessIdentity {
	found := false
	byParent := map[int][]treeEntry{}
	for _, entry := range entries {
		if entry.pid == rootPid {
			found = true
		}
		byParent[entry.parentPid] = append(byParent[entry.parentPid], entry)
	}
	if !found {
		return nil
	}
	visited := map[int]bool{}
	var result []ProcessIdentity
	var visit func(pid int)
	visit = func(pid int) {
		if visited[pid] {
			return
		}
		visited[pid] = true
		for _, child := range byParent[pid] {
			visit(child.pid)
		}
		if identity, ok := started(pid); ok {
			result = append(result, ProcessIdentity{Pid: pid, Started: identity})
		}
	}
	visit(rootPid)
	return result
}

type posixInspector struct{ internals ProcessInspectorInternals }

func (p posixInspector) SignalGroup(pgid int, signal subprocess.TerminalSignal) error {
	return p.internals.Kill(-pgid, signal)
}

type linuxProcessInspector struct {
	posixInspector
	arch string
}

func (l *linuxProcessInspector) ForegroundPgid(shellPid int) (int, bool) {
	stat := readLinuxStat(l.internals, shellPid)
	if stat == nil || stat.Tpgid <= 0 {
		return 0, false
	}
	return stat.Tpgid, true
}

func (l *linuxProcessInspector) IsStdinWaiting(pgid, shellPid int) bool {
	tables := linuxSyscallTables(l.arch)
	if tables == nil {
		return false
	}
	shell := readLinuxStat(l.internals, shellPid)
	if shell == nil {
		return false
	}
	terminalDevice, ok := readLinuxTerminalDevice(l.internals, shellPid, shell.TtyDevice, -1)
	if !ok {
		return false
	}
	pids, _ := numericEntries(l.internals, "/proc")
	for _, pid := range pids {
		process := readLinuxStat(l.internals, pid)
		if process == nil || process.Pgrp != pgid {
			continue
		}
		tids, _ := numericEntries(l.internals, fmt.Sprintf("/proc/%d/task", pid))
		for _, tid := range tids {
			info := readSyscall(l.internals, pid, tid)
			if info == nil || !syscallWaitsOnStdin(l.internals, pid, tid, info, tables) {
				continue
			}
			if device, ok := readLinuxTerminalDevice(l.internals, pid, process.TtyDevice, tid); ok && device == terminalDevice {
				return true
			}
		}
	}
	return false
}

func (l *linuxProcessInspector) IsAlive(identity ProcessIdentity) bool {
	stat := readLinuxStat(l.internals, identity.Pid)
	return stat != nil && stat.Started == identity.Started && !quiescent(stat.State)
}

func (l *linuxProcessInspector) SignalProcess(identity ProcessIdentity, signal subprocess.TerminalSignal) error {
	if l.IsAlive(identity) {
		return l.internals.Kill(identity.Pid, signal)
	}
	return nil
}

func (l *linuxProcessInspector) Snapshot() (ProcessSnapshot, error) {
	pids, ok := numericEntries(l.internals, "/proc")
	if !ok {
		return nil, errors.New("Cannot inspect processes: /proc directory is unreadable")
	}
	complete := true
	rows := make([]processRow, 0, len(pids))
	for _, pid := range pids {
		stat := readLinuxStat(l.internals, pid)
		if stat == nil {
			complete = false
			continue
		}
		rows = append(rows, processRow{
			ProcessIdentity: ProcessIdentity{Pid: pid, Started: stat.Started},
			parentPid:       stat.ParentPid, session: stat.Session, state: stat.State,
		})
	}
	return newPosixSnapshot(rows, complete), nil
}

var macRow = regexp.MustCompile(`^\s*(\d+)\s+(\d+)\s+(.+?)\s*$`)

// macProcessTable: `ps` exposes neither the session id nor a state column in
// this format, so a macOS row answers presence and parentage only.
func macProcessTable(internals ProcessInspectorInternals) ([]processRow, bool, error) {
	text, err := internals.Exec("/bin/ps", []string{"-axo", "pid=,ppid=,lstart="})
	if err != nil {
		return nil, false, err
	}
	complete := true
	var rows []processRow
	for _, line := range strings.Split(text, "\n") {
		match := macRow.FindStringSubmatch(line)
		if match == nil {
			if strings.TrimSpace(line) != "" {
				complete = false
			}
			continue
		}
		pid, _ := strconv.Atoi(match[1])
		parent, _ := strconv.Atoi(match[2])
		rows = append(rows, processRow{ProcessIdentity: ProcessIdentity{Pid: pid, Started: match[3]}, parentPid: parent, session: -1})
	}
	return rows, complete, nil
}

type macProcessInspector struct{ posixInspector }

func (m *macProcessInspector) ForegroundPgid(shellPid int) (int, bool) {
	text, err := m.internals.Exec("/bin/ps", []string{"-o", "tpgid=", "-p", strconv.Itoa(shellPid)})
	if err != nil {
		return 0, false
	}
	value, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || value <= 0 {
		return 0, false
	}
	return value, true
}

func (m *macProcessInspector) IsStdinWaiting(int, int) bool { return false }

func (m *macProcessInspector) IsAlive(identity ProcessIdentity) bool {
	rows, _, err := macProcessTable(m.internals)
	if err != nil {
		return false
	}
	for _, row := range rows {
		if row.Pid == identity.Pid && row.Started == identity.Started {
			return true
		}
	}
	return false
}

func (m *macProcessInspector) SignalProcess(identity ProcessIdentity, signal subprocess.TerminalSignal) error {
	if m.IsAlive(identity) {
		return m.internals.Kill(identity.Pid, signal)
	}
	return nil
}

func (m *macProcessInspector) Snapshot() (ProcessSnapshot, error) {
	rows, complete, err := macProcessTable(m.internals)
	if err != nil {
		return nil, err
	}
	return newPosixSnapshot(rows, complete), nil
}

// nodeArch maps GOARCH to Node's process.arch vocabulary.
func nodeArch(goarch string) string {
	switch goarch {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	}
	return goarch
}

// CreateProcessInspector creates the supported platform inspector. platform
// and arch use Node vocabulary ("linux", "darwin", "win32"; "x64", "arm64");
// "" selects the running host. A zero internals selects the OS bindings.
func CreateProcessInspector(platform, arch string, internals *ProcessInspectorInternals) (ProcessInspector, error) {
	if platform == "" {
		platform = nodePlatform(runtime.GOOS)
	}
	if arch == "" {
		arch = nodeArch(runtime.GOARCH)
	}
	resolved := defaultInspectorInternals()
	if internals != nil {
		resolved = *internals
	}
	switch platform {
	case "linux":
		return &linuxProcessInspector{posixInspector: posixInspector{resolved}, arch: arch}, nil
	case "darwin":
		return &macProcessInspector{posixInspector{resolved}}, nil
	case "win32":
		return CreateWindowsProcessInspector(nil), nil
	}
	return nil, fmt.Errorf("subprocess-local: terminal inspection is unsupported on platform %s", platform)
}

// nodePlatform maps GOOS to Node's process.platform vocabulary.
func nodePlatform(goos string) string {
	if goos == "windows" {
		return "win32"
	}
	return goos
}
