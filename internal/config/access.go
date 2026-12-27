package config

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"slices"
)

// ProfileVersion returns an opaque fingerprint of a profile definition so
// metrics can distinguish runs made with different routing or limits.
func ProfileVersion(p Profile) string {
	b, _ := json.Marshal(p)
	sum := sha1.Sum(b)
	return hex.EncodeToString(sum[:6])
}

type WorkerAccess string

const (
	Inspect WorkerAccess = "inspect"
	Verify  WorkerAccess = "verify"
	Write   WorkerAccess = "write"
)

// Access derives worker capabilities from the permission policy and tool list.
func (w WorkerConfig) Access(p Permissions) WorkerAccess {
	if p.Write != "deny" && (len(w.Tools) == 0 || slices.Contains(w.Tools, "write_file") || slices.Contains(w.Tools, "edit_file")) {
		return Write
	}
	if p.Shell != "deny" && (len(w.Tools) == 0 || slices.Contains(w.Tools, "shell") || slices.Contains(w.Tools, "run_check")) {
		return Verify
	}
	return Inspect
}
