package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWebBundleBudget keeps the initial payload and syntax-highlighting
// grammars bounded. It fails if a full highlight.js language bundle is pulled
// back into one chunk or a lazy grammar balloons.
func TestWebBundleBudget(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join("dist", "assets"))
	if err != nil {
		t.Fatal(err)
	}
	foundGo := false
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		name := entry.Name()
		switch {
		case strings.HasSuffix(name, ".js"):
			if info.Size() > 500*1024 {
				t.Fatalf("JS chunk %s is %d bytes, budget 512000; keep grammars lazy or split code", name, info.Size())
			}
			if strings.HasPrefix(name, "index-") && info.Size() > 250*1024 {
				t.Fatalf("initial JS chunk %s is %d bytes, budget 256000", name, info.Size())
			}
			if strings.HasPrefix(name, "highlight-") && info.Size() > 100*1024 {
				t.Fatalf("highlight chunk %s is %d bytes, budget 102400; core should not include all grammars", name, info.Size())
			}
			if strings.HasPrefix(name, "go-") {
				foundGo = true
				if info.Size() > 10*1024 {
					t.Fatalf("Go grammar chunk %s is unexpectedly large: %d bytes", name, info.Size())
				}
			}
		case strings.HasSuffix(name, ".css"):
			if info.Size() > 220*1024 {
				t.Fatalf("CSS chunk %s is %d bytes, budget 225280", name, info.Size())
			}
		}
	}
	if !foundGo {
		t.Fatal("Go grammar is not emitted as a lazy chunk")
	}
	html, err := os.ReadFile(filepath.Join("dist", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(html), `/assets/highlight-`) {
		t.Fatal("highlight core should be loaded on demand, not from index.html")
	}
}
