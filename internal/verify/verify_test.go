package verify

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/texhik/conclave/internal/config"
)

func TestRunAutoDetectsGoTests(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/verifytest\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ok_test.go"), []byte("package verifytest\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := Run(context.Background(), &config.Config{}, dir)
	if res.Status != StatusPassed || !res.OK() || len(res.Commands) != 1 || res.Commands[0].Command != "go test ./..." {
		t.Fatalf("result = %+v", res)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad_test.go"), []byte("package verifytest\nimport \"testing\"\nfunc TestBad(t *testing.T) { t.Fatal(\"boom\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res = Run(context.Background(), &config.Config{}, dir)
	if res.Status != StatusFailed || res.OK() || res.Commands[0].ExitCode == 0 || !strings.Contains(res.Commands[0].Output, "boom") {
		t.Fatalf("failing result = %+v", res)
	}
	formatted := Format(res, 2000)
	if !strings.Contains(formatted, "verification: failed") || !strings.Contains(formatted, "boom") {
		t.Fatalf("formatted = %q", formatted)
	}
}

func TestRunUsesConfiguredCommandsAndSkipsWithoutDetection(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{Verification: config.VerificationConfig{Commands: []string{"echo configured-ok"}}}
	res := Run(context.Background(), cfg, dir)
	if res.Status != StatusPassed || len(res.Commands) != 1 || !strings.Contains(res.Commands[0].Output, "configured-ok") {
		t.Fatalf("configured result = %+v", res)
	}
	res = Run(context.Background(), &config.Config{}, dir)
	if res.Status != StatusSkipped || Format(res, 1000) != "verification: skipped (no verification commands)" {
		t.Fatalf("skipped result = %+v (%q)", res, Format(res, 1000))
	}
}

func TestRunDeniedShellDoesNotExecute(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{Permissions: config.Permissions{Shell: "deny"}}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/demo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, commands := range [][]string{nil, {"echo changed > marker"}} {
		cfg.Verification.Commands = commands
		result := Run(t.Context(), cfg, dir)
		if result.OK() || !strings.Contains(Format(result, 1000), "shell is disabled") {
			t.Fatalf("expected permission failure: %+v", result)
		}
		if _, err := os.Stat(filepath.Join(dir, "marker")); !os.IsNotExist(err) {
			t.Fatal("command executed")
		}
	}
}

func TestVerificationDetectsTreeChanges(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-qm", "initial", "--allow-empty"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(b), err)
		}
	}
	for _, command := range []string{"echo artifact > output", "echo replaced > output", "git add output && echo changed > output"} {
		cfg := &config.Config{Verification: config.VerificationConfig{Commands: []string{command}}}
		res := Run(t.Context(), cfg, dir)
		if res.OK() || !strings.Contains(Format(res, 1000), "verification changed") {
			t.Fatalf("%+v", res)
		}
	}
}

func TestCommandPreservesDiagnosticTail(t *testing.T) {
	result := runCommand(t.Context(), t.TempDir(), "printf 'start%90000s' x; echo diagnostic >&2; exit 7")
	if result.ExitCode != 7 || len(result.Output) > 64100 || !strings.Contains(result.Output, "omitted") ||
		!strings.HasPrefix(result.Output, "start") || !strings.HasSuffix(result.Output, "diagnostic") {
		t.Fatalf("exit %d, bytes %d", result.ExitCode, len(result.Output))
	}
	if !strings.HasSuffix(Format(Result{Status: StatusFailed, Commands: []Command{result}}, 1200), "diagnostic") {
		t.Fatal("lost diagnostic in review report")
	}
}
