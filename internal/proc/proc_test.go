package proc

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCommand_Echo_PrintsOutput(t *testing.T) {
	cmd, err := Command(context.Background(), t.TempDir(), "echo conclave-proc")
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Command echo: %v (%s)", err, out)
	}
	if !strings.Contains(string(out), "conclave-proc") {
		t.Fatalf("Command echo = %q, want substring %q", out, "conclave-proc")
	}
}

func TestFindShell_Windows_SkipsWSLBash(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("WSL bash lookup is Windows-specific")
	}
	got, err := findShell()
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(filepath.Clean(got))
	if strings.Contains(lower, `\windows\system32\bash.exe`) {
		t.Fatalf("findShell() = %q, want Git sh.exe rather than WSL bash", got)
	}
	if _, err := os.Stat(got); err != nil {
		t.Fatalf("findShell() = %q: %v", got, err)
	}
}
