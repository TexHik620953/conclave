package proc

import (
	"fmt"
	"strings"
)

// Output retains the start and end of a command's output in fixed space.
// As with bytes.Buffer, use one writer per stream or share the same pointer
// between exec.Cmd.Stdout and Stderr (os/exec serializes those writes).
type Output struct {
	head, tail []byte
	next       int
	total      int64
}

func NewOutput(limit int) *Output {
	return &Output{head: make([]byte, 0, limit/2), tail: make([]byte, limit-limit/2)}
}

func (o *Output) Write(p []byte) (int, error) {
	n := len(p)
	o.total += int64(n)
	h := min(n, cap(o.head)-len(o.head))
	o.head = append(o.head, p[:h]...)
	p = p[h:]
	if len(p) >= len(o.tail) {
		copy(o.tail, p[len(p)-len(o.tail):])
		o.next = 0
	} else if len(p) != 0 {
		k := copy(o.tail[o.next:], p)
		copy(o.tail, p[k:])
		o.next = (o.next + len(p)) % len(o.tail)
	}
	return n, nil
}

func (o *Output) String() string {
	var b strings.Builder
	b.Write(o.head)
	remaining := o.total - int64(len(o.head))
	if remaining <= int64(len(o.tail)) {
		b.Write(o.tail[:remaining])
	} else {
		fmt.Fprintf(&b, "\n...[omitted %d bytes]...\n", remaining-int64(len(o.tail)))
		b.Write(o.tail[o.next:])
		b.Write(o.tail[:o.next])
	}
	return strings.ToValidUTF8(b.String(), "�")
}
