package colabgpu

import (
	"bytes"
	"io"
	"sync/atomic"
)

// lineKilled opens what the heavy-run line says when a signal ends its program.
const lineKilled = "ended: signal TERM from outside"

// lineNotices passes on what the heavy-run line's program says, a line at a time.
// Once leaving is set, the signal that ends it is this run's own move to Colab,
// so its report of a signal from outside is dropped.
type lineNotices struct {
	w       io.Writer
	leaving atomic.Bool
	partial []byte
}

func (n *lineNotices) Write(p []byte) (int, error) {
	n.partial = append(n.partial, p...)
	for {
		end := bytes.IndexByte(n.partial, '\n')
		if end < 0 {
			return len(p), nil
		}
		n.pass(n.partial[:end+1])
		n.partial = n.partial[end+1:]
	}
}

func (n *lineNotices) flush() {
	n.pass(n.partial)
	n.partial = nil
}

func (n *lineNotices) pass(line []byte) {
	if len(line) == 0 || n.leaving.Load() && bytes.HasPrefix(line, []byte(lineKilled)) {
		return
	}
	// A failed write must not stop the copy, which would leave the line's
	// program writing into a full pipe.
	_, _ = n.w.Write(line)
}
