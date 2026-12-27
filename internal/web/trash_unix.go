//go:build !windows

package web

import (
	"context"
	"os/exec"
	"runtime"
	"time"
)

// Both APIs fail on volumes without trash support. Never fall back to rm.
func moveToTrash(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if runtime.GOOS == "darwin" {
		const script = `ObjC.import('Foundation')
function run(argv) {
  const url = $.NSURL.fileURLWithPath(argv[0])
  if (!$.NSFileManager.defaultManager.trashItemAtURLResultingItemURLError(url, null, null)) throw Error('Trash unavailable')
}`
		return exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", script, path).Run()
	}
	return exec.CommandContext(ctx, "gio", "trash", "--", path).Run()
}
