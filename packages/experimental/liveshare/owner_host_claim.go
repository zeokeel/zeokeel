// Port of DSH packages/experimental/liveshare/src/host/owner-host-claim.ts.
//
// One running host's claim on a LiveShare owner state directory.
//
// Two hosts that start on the same home restore the same persisted shares. A
// Relay registration belongs to one host at a time, so this claim names the host
// that owns the state: the holder restores, registers, and mutates the shares,
// and every other host reads them without publishing anything.
//
// The claim is created exclusively (a link publishes the whole staged record or
// fails because the name exists), so at most one creator wins on a local
// filesystem. A holder is live while its recorded pid is; a record left by a
// process that is gone is reclaimed by the next host, and so is one that names
// this process. There is deliberately no deadline that could expropriate a
// stalled holder.

package liveshare

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// OwnerHostClaimFilename is the claim file's base name inside the owner state
// directory.
const OwnerHostClaimFilename = "owner-host.json"

// OwnerHostClaimHeldError reports another running host that already owns this
// owner state directory.
type OwnerHostClaimHeldError struct {
	// HolderPid is the process that holds the claim, or this process when its
	// own claim blocks it.
	HolderPid int
}

// Error implements error.
func (e *OwnerHostClaimHeldError) Error() string {
	return fmt.Sprintf("the LiveShare owner state is held by dsh pid %d", e.HolderPid)
}

// OwnerHostClaim is one held claim, released exactly once by the host that took
// it.
type OwnerHostClaim struct {
	path   string
	hostID string
}

// HostID is the record this claim carries, which names the holder that took it.
func (c *OwnerHostClaim) HostID() string { return c.hostID }

// Release releases the claim when this process still holds it.
func (c *OwnerHostClaim) Release() { releaseClaim(c.path, c.hostID) }

// Holds reports whether the claim file still names this host: a successor can
// replace the record while this host runs.
func (c *OwnerHostClaim) Holds() bool { return claimStillHeld(c.path, c.hostID) }

// OwnerHostClaimOptions carries the liveness probe a test can replace.
type OwnerHostClaimOptions struct {
	// Alive reports whether the recorded holder is still running; nil uses the
	// process probe.
	Alive func(pid int) bool
}

// OwnerHostClaimPath is the claim file path for one owner state directory.
func OwnerHostClaimPath(dir string) string { return filepath.Join(dir, OwnerHostClaimFilename) }

// ClaimOwnerHost claims one owner state directory for this process.
func ClaimOwnerHost(dir string, options OwnerHostClaimOptions) (*OwnerHostClaim, error) {
	path := OwnerHostClaimPath(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	hostID := randomHostID()
	record, err := json.Marshal(map[string]any{"hostId": hostID, "pid": os.Getpid()})
	if err != nil {
		return nil, err
	}
	alive := options.Alive
	if alive == nil {
		alive = processAlive
	}
	for attempt := 0; attempt < 2; attempt++ {
		if publishClaim(path, record, hostID) {
			return &OwnerHostClaim{path: path, hostID: hostID}, nil
		}
		current, ok := readClaim(path)
		if !ok {
			continue
		}
		// An unreadable record states no holder to judge, and may be the one a
		// concurrent host is still publishing: it is left alone, so this host
		// reports the state as held and never removes it.
		if holder, ok := claimPidOf(current); ok && holder != os.Getpid() && alive(holder) {
			return nil, &OwnerHostClaimHeldError{HolderPid: holder}
		}
		removeObservedClaim(path, current)
	}
	raced, ok := readClaim(path)
	if !ok {
		return nil, &OwnerHostClaimHeldError{HolderPid: os.Getpid()}
	}
	holder, held := claimPidOf(raced)
	if !held {
		holder = os.Getpid()
	}
	return nil, &OwnerHostClaimHeldError{HolderPid: holder}
}

// publishClaim publishes one claim record under its final name, or reports that
// another record already holds it.
func publishClaim(path string, record []byte, hostID string) bool {
	staged := path + "." + hostID + ".tmp"
	if err := os.WriteFile(staged, record, 0o600); err != nil {
		return false
	}
	defer os.Remove(staged)
	if err := os.Link(staged, path); err != nil {
		return false
	}
	return true
}

func readClaim(path string) ([]byte, bool) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return content, true
}

// removeObservedClaim removes one claim record this call judged reclaimable,
// unless another host published one first.
func removeObservedClaim(path string, observed []byte) {
	current, ok := readClaim(path)
	if !ok || string(current) != string(observed) {
		return
	}
	unlinkClaim(path)
}

// releaseClaim removes one claim while the file still names the host that took
// it.
func releaseClaim(path, hostID string) {
	content, ok := readClaim(path)
	if !ok {
		return
	}
	var record map[string]any
	if err := json.Unmarshal(content, &record); err != nil {
		return
	}
	if current, ok := record["hostId"].(string); !ok || current != hostID {
		return
	}
	unlinkClaim(path)
}

// claimPidOf reads the pid one claim record names.
func claimPidOf(content []byte) (int, bool) {
	var record map[string]any
	if err := json.Unmarshal(content, &record); err != nil {
		return 0, false
	}
	pid, ok := record["pid"].(float64)
	if !ok || pid != float64(int(pid)) || pid <= 0 {
		return 0, false
	}
	return int(pid), true
}

func claimStillHeld(path, hostID string) bool {
	content, ok := readClaim(path)
	if !ok {
		return false
	}
	var record map[string]any
	if err := json.Unmarshal(content, &record); err != nil {
		return false
	}
	current, ok := record["hostId"].(string)
	return ok && current == hostID
}

func unlinkClaim(path string) {
	_ = os.Remove(path)
}

// randomHostID is the 9-byte unpadded base64url host id DSH mints.
func randomHostID() string {
	var bytes [9]byte
	_, _ = rand.Read(bytes[:])
	return Base64URL(bytes[:])
}

var _ = errors.New
