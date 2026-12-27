package axi

import "strings"

// typed is what to call an unknown command: both words when the first one
// names a group of actions, such as "tab".
func (t *Tool) typed(args []string) string {
	for _, c := range t.Commands {
		if len(args) > 1 && strings.HasPrefix(c.Name, args[0]+" ") && !strings.HasPrefix(args[1], "-") {
			return args[0] + " " + args[1]
		}
	}
	return args[0]
}
