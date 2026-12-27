package pathx

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWithinRejectsPrefixSiblingAndParent(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "inside")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if !Within(root, inside) || !Within(root, root) {
		t.Fatal("inside path rejected")
	}
	if Within(root, filepath.Join(root+"-sibling", "file")) {
		t.Fatal("prefix sibling accepted")
	}
	if Within(root, filepath.Join(root, "..", "outside")) {
		t.Fatal("parent traversal accepted")
	}
	if Within(root, "") || Within("", root) {
		t.Fatal("empty path accepted")
	}
}

func TestWithinResolvesSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if Within(root, filepath.Join(link, "file.txt")) {
		t.Fatal("symlink escape accepted")
	}
}
