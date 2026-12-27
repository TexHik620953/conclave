package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
)

func TestWorkerAccess(t *testing.T) {
	for _, tc := range []struct {
		names []string
		p     config.Permissions
		want  config.WorkerAccess
	}{
		{nil, config.Permissions{}, config.Write},
		{[]string{"read_file", "git"}, config.Permissions{}, config.Inspect},
		{[]string{"shell", "git"}, config.Permissions{}, config.Verify},
		{[]string{"run_check"}, config.Permissions{}, config.Verify},
		{[]string{"shell"}, config.Permissions{Shell: "deny"}, config.Inspect},
		{nil, config.Permissions{Write: "deny", Shell: "deny"}, config.Inspect},
	} {
		cfg := &config.Config{Permissions: tc.p, Verification: config.VerificationConfig{Commands: []string{"echo ok"}}}
		w := config.WorkerConfig{Tools: tc.names}
		reg := WorkerRegistry(cfg, w, t.TempDir())
		if w.Access(tc.p) != tc.want {
			t.Fatal(tc)
		}
		for _, name := range []string{"shell", "write_file", "edit_file", "run_check", "create_fixture"} {
			want := tc.want == config.Write
			if name == "run_check" || name == "create_fixture" {
				want = tc.want == config.Verify
			}
			if _, ok := reg.Get(name); ok != want {
				t.Fatalf("%v: %s present=%v", tc, name, ok)
			}
		}
	}
}

func TestFixtureJSONCommand(t *testing.T) {
	if os.Getenv("CONCLAVE_FIXTURE") == "" {
		t.Skip("only run as fixture consumer")
	}
	b, err := io.ReadAll(os.Stdin)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(b) {
		fmt.Println("invalid JSON input")
		os.Exit(7)
	}
}

func TestWorkerCheck(t *testing.T) {
	dir := t.TempDir()
	temp := t.TempDir()
	for _, k := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(k, temp)
	}
	t.Setenv("CONCLAVE_TEST_SECRET", "secret")
	path := filepath.Join(dir, "control")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "control"}} {
		c := exec.Command("git", args...)
		c.Dir = dir
		if b, err := c.CombinedOutput(); err != nil {
			t.Fatal(string(b), err)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Verification: config.VerificationConfig{Commands: []string{
		`test -z "$CONCLAVE_TEST_SECRET" && test "$(cat control)" = original && echo changed > control && cat && cat "$CONCLAVE_FIXTURE" && exit 7`,
		`echo started; sleep 20`,
		fmt.Sprintf(`"%s" -test.run=^TestFixtureJSONCommand$`, filepath.ToSlash(exe)),
	}}}
	w := config.WorkerConfig{Tools: []string{"run_check"}}
	env := Env{Cwd: dir, ReadOnly: true}
	reg := WorkerRegistry(cfg, w, dir)
	create, _ := reg.Get("create_fixture")
	check, _ := reg.Get("run_check")
	id, err := create.Run(t.Context(), env, json.RawMessage(`{"content":"{invalid"}`))
	if err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(fmt.Sprintf(`{"check_id":1,"fixture_id":%q}`, id))
	other, _ := WorkerRegistry(cfg, w, dir).Get("run_check")
	if _, err := other.Run(t.Context(), env, args); err == nil {
		t.Fatal("shared fixture across attempts")
	}
	for _, bad := range []string{`{"check_id":1,"fixture_id":"../input"}`, `{"check_id":4}`} {
		if _, err := check.Run(t.Context(), env, json.RawMessage(bad)); err == nil {
			t.Fatal(bad)
		}
	}
	output, err := check.Run(t.Context(), env, args)
	if err != nil || !strings.Contains(output, "exit: 7\n{invalid{invalid") {
		t.Fatalf("%q %v", output, err)
	}
	output, err = check.Run(t.Context(), env, json.RawMessage(fmt.Sprintf(`{"check_id":3,"fixture_id":%q}`, id)))
	if err != nil || !strings.Contains(output, "exit: 7\ninvalid JSON input") {
		t.Fatalf("JSON consumer: %q %v", output, err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "original" {
		t.Fatal("control modified")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	output, err = check.Run(ctx, env, json.RawMessage(`{"check_id":2}`))
	if err != context.DeadlineExceeded || !strings.Contains(output, "started") {
		t.Fatalf("cancel: %q %v", output, err)
	}
	if files, err := filepath.Glob(filepath.Join(temp, "conclave-check-*")); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}
