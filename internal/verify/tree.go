package verify

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// treeState covers HEAD, tracked edits and untracked non-ignored artifacts.
// Stream tracked diffs and file contents; no staging in the worker's index.
func treeState(ctx context.Context, dir string) (string, error) {
	h := sha256.New()
	for _, args := range [][]string{{"rev-parse", "HEAD"}, {"diff", "--no-ext-diff", "--no-textconv", "--binary", "HEAD"}} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Stdout = h
		if err := cmd.Run(); err != nil {
			return "", err
		}
	}
	cmd := exec.CommandContext(ctx, "git", "ls-files", "--others", "--exclude-standard", "-z")
	cmd.Dir = dir
	files, err := cmd.Output()
	if err != nil {
		return "", err
	}
	for _, name := range strings.Split(string(files), "\x00") {
		if name == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%d:%d:", name, info.Mode(), info.Size())
		switch {
		case info.Mode().IsRegular():
			f, err := os.Open(path)
			if err != nil {
				return "", err
			}
			_, err = io.Copy(h, f)
			f.Close()
			if err != nil {
				return "", err
			}
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return "", err
			}
			io.WriteString(h, target)
		default:
			return "", fmt.Errorf("unsupported artifact: %s", name)
		}
	}
	return string(h.Sum(nil)), nil
}
