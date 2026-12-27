package fleetstats

import (
	"fmt"
	"sort"

	"github.com/kayis-rahman/ft-axi/internal/toon"
)

type rework struct {
	key                                                            string
	findings, redChecks, failures, limitStops, interrupts, replies int
}

// total leaves out stops at a usage limit: they delay a task but redo
// nothing.
func (r rework) total() int {
	return r.findings + r.redChecks + r.failures + r.interrupts + r.replies
}

func writeRework(d *toon.Doc, events, replies []Row, top int, extra []string) {
	byKey := map[string]*rework{}
	get := func(key string) *rework {
		if byKey[key] == nil {
			byKey[key] = &rework{key: key}
		}
		return byKey[key]
	}
	for _, e := range events {
		r := get(e.Str("key"))
		r.findings = int(e.Num("findings"))
		r.redChecks = int(e.Num("red_checks"))
		r.failures = int(e.Num("failures"))
		r.limitStops = int(e.Num("limit_stops"))
		r.interrupts = int(e.Num("interrupts"))
	}
	for _, c := range replies {
		get(c.Str("key")).replies = int(c.Num("replies"))
	}

	all := rework{key: "all"}
	var tasks []rework
	for _, r := range byKey {
		all.findings += r.findings
		all.redChecks += r.redChecks
		all.failures += r.failures
		all.limitStops += r.limitStops
		all.interrupts += r.interrupts
		all.replies += r.replies
		if r.total() > 0 {
			tasks = append(tasks, *r)
		}
	}
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].total() != tasks[j].total() {
			return tasks[i].total() > tasks[j].total()
		}
		return tasks[i].key < tasks[j].key
	})

	var rows [][]any
	shown := tasks[:min(top, len(tasks))]
	if len(shown) > 0 {
		for _, r := range append([]rework{all}, shown...) {
			row := []any{r.key, r.total(), r.findings, r.replies}
			rows = append(rows, withExtra(row, extra, column{"red_checks", r.redChecks}, column{"failures", r.failures},
				column{"interrupts", r.interrupts}, column{"limit_stops", r.limitStops}))
		}
		d.Field("rework_count", fmt.Sprintf("%d of %d tasks with rework, after the row for all of them", len(shown), len(tasks)))
	}
	d.Table("rework", "0 tasks with rework in this window",
		withNames([]string{"task", "total", "findings", "replies"}, extra, "red_checks", "failures", "interrupts", "limit_stops"), rows)
}
