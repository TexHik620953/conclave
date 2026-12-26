package verify

import (
	"context"
	"os"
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
