package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
)

func TestEditMismatchReturnsVersionLineHintAndNeverWrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "main.go")
	content := "package main\n\nfunc greeting() string {\n\treturn \"hello\"\n}\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	env := Env{Cwd: dir, Mode: domain.ModeBuild, Permissions: config.Permissions{}}
	tool, _ := Builtins().Get("edit_file")
	_, err := tool.Run(context.Background(), env, json.RawMessage(`{"path":"main.go","old_string":"return \"hello\"\n\tpanic(\"missing\")","new_string":"x"}`))
	var mismatch *EditMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("error = %v, want EditMismatchError", err)
	}
	if mismatch.Version == "" || mismatch.Line == 0 {
		t.Fatalf("diagnostic = %#v", mismatch)
	}
	msg := err.Error()
	for _, want := range []string{"version " + mismatch.Version, "near line", "read_file offset=", "Exact editing only"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("diagnostic missing %q: %s", want, msg)
		}
	}
	if data, _ := os.ReadFile(path); string(data) != content {
		t.Fatalf("file was modified on mismatch: %q", data)
	}
	// read_file exposes the version so the next edit can pin it.
	read, _ := Builtins().Get("read_file")
	out, err := read.Run(context.Background(), env, json.RawMessage(`{"path":"main.go"}`))
	if err != nil || !strings.Contains(out, "version: "+mismatch.Version) {
		t.Fatalf("read_file version = %q %v", out, err)
	}
	// A stale expected version is rejected before any fuzzy or exact write.
	args, _ := json.Marshal(map[string]any{"path": "main.go", "old_string": "return \"hello\"", "new_string": "return \"bye\"", "version": "deadbeef"})
	if _, err := tool.Run(context.Background(), env, args); err == nil || !strings.Contains(err.Error(), "file version mismatch") {
		t.Fatalf("stale version edit = %v", err)
	}
}

func TestReadSymbolReturnsOnlyRequestedGoDeclaration(t *testing.T) {
	dir := t.TempDir()
	src := `package sample

const Answer = 42

type Report struct {
	Total int
}

func (r Report) Sum() int {
	return r.Total + Answer
}

func Unrelated() string {
	return "noise"
}
`
	if err := os.WriteFile(filepath.Join(dir, "sample.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	env := Env{Cwd: dir, Mode: domain.ModePlan, Permissions: config.Permissions{}}
	tool, _ := Builtins().Get("read_symbol")
	out, err := tool.Run(context.Background(), env, json.RawMessage(`{"path":"sample.go","symbol":"Report.Sum"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "symbol: Report.Sum") || !strings.Contains(out, "return r.Total + Answer") || strings.Contains(out, "Unrelated") {
		t.Fatalf("read_symbol = %q", out)
	}
	if _, err := tool.Run(context.Background(), env, json.RawMessage(`{"path":"sample.go","symbol":"Missing"}`)); err == nil || !strings.Contains(err.Error(), "available:") {
		t.Fatalf("missing symbol error = %v", err)
	}
}

func TestGoCheckFormatsChangedFilesAndReturnsCompactDiff(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "go@example.com"}, {"config", "user.name", "go"}, {"config", "core.autocrlf", "false"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	path := filepath.Join(dir, "main.go")
	if err := os.WriteFile(path, []byte("package main\nfunc main(){println(\"x\")}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "main.go"}, {"commit", "-qm", "unformatted"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(path, []byte("package main\nfunc main() { println( \"x\" ) }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := Env{Cwd: dir, Mode: domain.ModeBuild, Permissions: config.Permissions{}, WriteScope: []string{"main.go"}}
	tool, ok := Builtins().Get("go_check")
	if !ok {
		t.Fatal("go_check missing")
	}
	out, err := tool.Run(context.Background(), env, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("go_check: %v\n%s", err, out)
	}
	if !strings.Contains(out, "gofmt: 1 file") || !strings.Contains(out, "diff:") {
		t.Fatalf("go_check output = %q", out)
	}
	if formatted, _ := os.ReadFile(path); !strings.Contains(string(formatted), "func main() {") {
		t.Fatalf("file was not formatted: %q", formatted)
	}
}
