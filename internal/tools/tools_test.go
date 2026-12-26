package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
)

func TestWriteEditReadAndSandbox(t *testing.T) {
	dir := t.TempDir()
	env := Env{Cwd: dir, Mode: domain.ModeBuild, Permissions: config.Permissions{OutsideCwd: "deny"}}
	r := Builtins()
	run := func(name, args string) string {
		tool, ok := r.Get(name)
		if !ok {
			t.Fatalf("missing %s", name)
		}
		out, err := tool.Run(context.Background(), env, json.RawMessage(args))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return out
	}
	run("write_file", `{"path":"a.txt","content":"one two one"}`)
	run("edit_file", `{"path":"a.txt","old_string":"two","new_string":"three"}`)
	got := run("read_file", `{"path":"a.txt"}`)
	if got == "" {
		t.Fatal("empty read")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "a.txt"))
	if string(b) != "one three one" {
		t.Fatalf("content = %q", b)
	}
	tool, _ := r.Get("read_file")
	if _, err := tool.Run(context.Background(), env, json.RawMessage(`{"path":"../escape"}`)); err == nil {
		t.Fatal("sandbox escape was allowed")
	}
	env.Mode = domain.ModePlan
	tool, _ = r.Get("write_file")
	if _, err := tool.Run(context.Background(), env, json.RawMessage(`{"path":"x","content":"y"}`)); err == nil {
		t.Fatal("write in plan mode was allowed")
	}
}

func TestWriteScopeRestrictsWrites(t *testing.T) {
	dir := t.TempDir()
	env := Env{Cwd: dir, Mode: domain.ModeBuild, WriteScope: []string{"internal/report/*.go", "cmd/expense/main.go"}}
	r := Builtins()
	write := func(path string) error {
		tool, _ := r.Get("write_file")
		_, err := tool.Run(context.Background(), env, json.RawMessage(`{"path":"`+path+`","content":"x"}`))
		return err
	}
	if err := write("internal/report/report.go"); err != nil {
		t.Fatalf("allowed write failed: %v", err)
	}
	if err := write("cmd/expense/main.go"); err != nil {
		t.Fatalf("allowed exact file write failed: %v", err)
	}
	if err := write("cmd/expense/other.go"); err == nil {
		t.Fatal("write outside exact file scope was allowed")
	}
	if err := write("README.md"); err == nil {
		t.Fatal("write outside scope was allowed")
	}
}

func TestReadOnlyShellGuard(t *testing.T) {
	allowed := []string{
		`go test ./...`,
		`cd internal && go test ./report -run TestX`,
		`go run ./cmd/expense report --file transactions.json --budgets budgets.json --month 2025-03 --format text`,
		`go build ./cmd/expense`,
		`go vet ./...`,
		`git status --short && cat README.md | head -20`,
	}
	for _, command := range allowed {
		if !shellAllowedReadOnly(command) {
			t.Errorf("read-only shell should allow %q", command)
		}
	}
	denied := []string{
		`cat > cmd/expense/main.go << 'EOF'`,
		`printf x > file`,
		`rm -rf dir`,
		`sed -i 's/a/b/' file`,
		`git commit -am x`,
		`go test ./... && rm -rf .`,
		`python3 -c "open('x','w').write('x')"`,
	}
	for _, command := range denied {
		if shellAllowedReadOnly(command) {
			t.Errorf("read-only shell should reject %q", command)
		}
	}
	dir := t.TempDir()
	env := Env{Cwd: dir, Mode: domain.ModeBuild, ReadOnly: true}
	tool, _ := Builtins().Get("shell")
	_, err := tool.Run(context.Background(), env, json.RawMessage(`{"command":"echo hacked > README.md"}`))
	var scopeErr *ScopeError
	if !errors.As(err, &scopeErr) {
		t.Fatalf("write shell error = %v, want ScopeError", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "README.md")); !os.IsNotExist(statErr) {
		t.Fatalf("read-only shell created a file: %v", statErr)
	}
}

func TestWriteScopeReturnsScopeError(t *testing.T) {
	dir := t.TempDir()
	env := Env{Cwd: dir, Mode: domain.ModeBuild, WriteScope: []string{"allowed.txt"}}
	tool, _ := Builtins().Get("write_file")
	_, err := tool.Run(context.Background(), env, json.RawMessage(`{"path":"other.txt","content":"x"}`))
	var scopeErr *ScopeError
	if !errors.As(err, &scopeErr) {
		t.Fatalf("write scope error = %v, want ScopeError", err)
	}
}
