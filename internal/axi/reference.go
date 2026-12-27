package axi

import (
	"fmt"
	"strings"
)

// Reference is the tool's actions as a Markdown list, for the generated skill
// file. It holds nothing read from this Mac.
func (t *Tool) Reference() string {
	var b strings.Builder
	for _, c := range t.Commands {
		if c.Hidden {
			continue
		}
		summary := strings.ReplaceAll(t.fill(c.Summary), "\n", " ")
		fmt.Fprintf(&b, "- `%s`: %s\n", t.usageLine(c), summary)
	}
	return b.String()
}
