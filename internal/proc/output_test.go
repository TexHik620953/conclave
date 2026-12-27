package proc

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBoundedOutput(t *testing.T) {
	data := strings.Repeat("0123456789abcdef", 10000)
	for _, limit := range []int{0, 1, 16, 33, 64000} {
		for _, chunk := range []int{1, 13, 4096, len(data)} {
			out := NewOutput(limit)
			for i := 0; i < len(data); i += chunk {
				part := data[i:min(i+chunk, len(data))]
				if n, err := out.Write([]byte(part)); err != nil || n != len(part) {
					t.Fatal(n, err)
				}
			}
			want := fmt.Sprintf("%s\n...[omitted %d bytes]...\n%s", data[:limit/2], len(data)-limit, data[len(data)-(limit-limit/2):])
			if out.String() != want || cap(out.head)+cap(out.tail) != limit {
				t.Fatalf("limit %d chunk %d", limit, chunk)
			}
		}
	}
	for _, s := range []string{"", "a", "123", "12345"} {
		out := NewOutput(5)
		out.Write([]byte(s))
		if out.String() != s {
			t.Fatalf("changed short output %q", s)
		}
	}
	out := NewOutput(5)
	out.Write([]byte("проверка UTF-8"))
	if !utf8.ValidString(out.String()) {
		t.Fatal("invalid UTF-8")
	}
}
