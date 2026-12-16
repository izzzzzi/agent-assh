package redact

import "bytes"

// Tail holds a bounded suffix for fleet. Drop partial credentials with their
// entire line and track PEM state even after the header leaves the buffer.
type Tail struct {
	data              []byte
	line              []byte
	skip, pem         bool
	Truncated, Masked bool
}

const tailWindow = 16 << 10

func (t *Tail) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		size := len(p)
		if i >= 0 {
			size = i + 1
		}
		if !t.skip {
			if len(t.line)+size > tailWindow {
				t.skip, t.Truncated = true, true
				t.data = nil
				t.pem = t.pem || pemBegin.Match(t.line) || pemBegin.Match(p[:size])
				t.line = nil
			} else {
				t.line = append(t.line, p[:size]...)
			}
		}
		if i >= 0 {
			t.flush()
		}
		p = p[size:]
	}
	return n, nil
}

func (t *Tail) flush() {
	line := t.line
	if t.skip {
		line = []byte("[line omitted]\n")
	}
	if t.pem || pemBegin.Match(line) {
		t.pem = !pemEnd.Match(line)
		t.Masked = true
		line = []byte("[REDACTED:pem]\n")
	}
	t.data = append(t.data, line...)
	if len(t.data) > 2*tailWindow {
		t.Truncated = true
		tail := t.data[len(t.data)-tailWindow:]
		t.data = append(t.data[:0], tail[bytes.IndexByte(tail, '\n')+1:]...)
	}
	t.line = t.line[:0]
	t.skip = false
}

func (t *Tail) Bytes() []byte {
	if len(t.line) > 0 || t.skip {
		t.flush()
	}
	return t.data
}
