package gitx

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnapshotIncludesUntrackedWithoutDirtyingIndex(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "a@b.c")
	run("config", "user.name", "a")
	run("config", "core.autocrlf", "false")
	os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("one"), 0o644)
	run("add", ".")
	run("commit", "-qm", "init")
	os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("two"), 0o644)
	os.WriteFile(filepath.Join(dir, "new.txt"), []byte("new"), 0o644)
	repo := Repo{Dir: dir}
	snap, err := repo.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("git", "-C", dir, "show", snap+":new.txt").Output()
	if err != nil || string(out) != "new" {
		t.Fatalf("snapshot missing untracked file: %v %q", err, out)
	}
	status, _ := exec.Command("git", "-C", dir, "status", "--porcelain").Output()
	if string(status) == "" {
		t.Fatal("snapshot modified the real working tree state")
	}
}

func TestCommitScopedExcludesArtifacts(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	run("config", "user.email", "a@b.c")
	run("config", "user.name", "a")
	run("config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-qm", "init")
	if err := os.MkdirAll(filepath.Join(dir, "internal", "report"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "internal", "report", "report.go"), []byte("package report\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "expense.exe"), []byte("binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := Repo{Dir: dir}
	if _, err := repo.CommitScoped(context.Background(), "scoped", []string{"internal/report"}); err != nil {
		t.Fatal(err)
	}
	names := run("show", "--name-only", "--format=", "HEAD")
	if !strings.Contains(names, "internal/report/report.go") || strings.Contains(names, "expense.exe") {
		t.Fatalf("committed files = %q", names)
	}
	status := run("status", "--porcelain")
	if !strings.Contains(status, "expense.exe") {
		t.Fatalf("artifact should remain untracked: %q", status)
	}
}

func TestDiscardOutsideScopes(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	run("config", "user.email", "a@b.c")
	run("config", "user.name", "a")
	run("config", "core.autocrlf", "false")
	if err := os.MkdirAll(filepath.Join(dir, "internal", "report"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "internal", "report", "report.go"), []byte("package report\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-qm", "init")
	base := run("rev-parse", "HEAD")
	repo := Repo{Dir: dir}
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(dir, "internal", "report", "report.go"), []byte("package report\n// changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "internal", "report", "new.go"), []byte("package report\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("changed outside scope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "artifact.exe"), []byte("binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	discarded, err := repo.DiscardOutsideScopes(ctx, base, []string{"internal/report"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(discarded, ",") != "README.md,artifact.exe" {
		t.Fatalf("discarded = %v", discarded)
	}
	if _, err := os.Stat(filepath.Join(dir, "artifact.exe")); !os.IsNotExist(err) {
		t.Fatalf("artifact should be removed: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "README.md")); string(b) != "old" {
		t.Fatalf("README was not restored: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "internal", "report", "report.go")); !strings.Contains(string(b), "changed") {
		t.Fatalf("in-scope change was lost: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "internal", "report", "new.go")); err != nil {
		t.Fatalf("in-scope new file was removed: %v", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("dirty verifier"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "cmd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cmd", "expense.exe"), []byte("binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	discarded, err = repo.DiscardOutsideScopes(ctx, base, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(discarded) < 3 {
		t.Fatalf("read-only discarded = %v", discarded)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "README.md")); string(b) != "old" {
		t.Fatalf("read-only cleanup did not restore README: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "internal", "report", "new.go")); !os.IsNotExist(err) {
		t.Fatalf("read-only cleanup left untracked source: %v", err)
	}
	if status := run("status", "--porcelain"); status != "" {
		t.Fatalf("worktree not clean after read-only cleanup: %q", status)
	}
}

func TestSnapshotExcludesConclaveRuntimeDir(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "a@b.c")
	run("config", "user.name", "a")
	run("config", "core.autocrlf", "false")
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("base\n"), 0o644)
	run("add", ".")
	run("commit", "-qm", "init")
	os.MkdirAll(filepath.Join(dir, ".conclave"), 0o755)
	os.WriteFile(filepath.Join(dir, ".conclave", "conclave.db"), []byte("db"), 0o644)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("changed\n"), 0o644)
	repo := Repo{Dir: dir}
	snap, err := repo.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "-C", dir, "cat-file", "-e", snap+":.conclave/conclave.db").Run(); err == nil {
		t.Fatal("snapshot included .conclave runtime file")
	}
	out, err := exec.Command("git", "-C", dir, "show", snap+":README.md").Output()
	if err != nil || string(out) != "changed\n" {
		t.Fatalf("snapshot missed tracked change: %v %q", err, out)
	}
}
