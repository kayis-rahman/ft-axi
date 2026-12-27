package fleetstats

import (
	"fmt"
	"io"
	"math"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// A review's spend columns cover the window, except a merged task's own cost,
// which is everything it spent up to now.
var (
	qProject = Query{"project", "SELECT key, name FROM v_projects_v1 WHERE key=?"}
	qMerged  = Query{"merged", "SELECT t.key key, t.title title, t.rigor rigor, t.closed_at closed_at, " +
		"(SELECT sum(u.cost) FROM v_usage_v1 u WHERE u.task_id=t.task_id) cost " +
		"FROM v_tasks_v1 t WHERE t.project_key=? AND t.closed_reason='merged' AND t.closed_at>=? AND t.closed_at<? " +
		"ORDER BY t.closed_at, t.key LIMIT ? OFFSET ?"}
	qClosed = Query{"closed", "SELECT coalesce(closed_reason,'no reason') reason, count(*) n FROM v_tasks_v1 " +
		"WHERE project_key=? AND closed_at>=? AND closed_at<? GROUP BY reason ORDER BY n DESC, reason"}
	qWaits = Query{"waits", "SELECT lane, sum(minutes) minutes, count(DISTINCT CASE WHEN minutes>0 THEN task_id END) tasks " +
		"FROM v_task_time_v1 WHERE project_key=? AND closed_at>=? AND closed_at<? GROUP BY lane ORDER BY minutes DESC, lane"}
	qWaiters = Query{"longest waits", "SELECT key, sum(minutes) minutes FROM v_task_time_v1 " +
		"WHERE project_key=? AND closed_at>=? AND closed_at<? AND lane IN ('checks','review','merging','waiting-on-you','waiting-in-line') " +
		"GROUP BY task_id HAVING sum(minutes)>0 ORDER BY minutes DESC, key LIMIT ? OFFSET ?"}
	// The event text is only matched here, never selected.
	qRework = Query{"rework", "WITH w(a,b,p) AS (SELECT ?,?,?) SELECT e.key key, " +
		"sum(e.kind='review' AND e.text LIKE 'review finding%') findings, " +
		"sum(e.kind='ci' AND e.text LIKE 'CI red%') red_checks, " +
		"sum(e.kind='failed' AND NOT (e.text LIKE '%limit%' OR e.text LIKE '%allowance%')) failures, " +
		"sum(e.kind='failed' AND (e.text LIKE '%limit%' OR e.text LIKE '%allowance%')) limit_stops, " +
		"sum(e.kind='interrupted') interrupts " +
		"FROM w, v_task_events_v1 e JOIN v_tasks_v1 t ON t.task_id=e.task_id " +
		"WHERE e.at>=w.a AND e.at<w.b AND t.project_key=w.p AND e.kind IN ('review','ci','failed','interrupted') " +
		"GROUP BY e.task_id ORDER BY key, e.task_id LIMIT ? OFFSET ?"}
	qReplies = Query{"captain replies", "WITH w(a,b,p) AS (SELECT ?,?,?) SELECT c.key key, count(*) replies " +
		"FROM w, v_card_threads_v1 c JOIN v_tasks_v1 t ON t.key=c.key " +
		"WHERE c.who='captain' AND c.at>=w.a AND c.at<w.b AND t.project_key=w.p GROUP BY c.key ORDER BY c.key LIMIT ? OFFSET ?"}
	qProjectSpend = Query{"project spend", "WITH w(a,b,p) AS (SELECT ?,?,?) SELECT u.model model, count(DISTINCT u.task_id) tasks, " + tokenSum + " tokens, sum(u.cost) cost " +
		"FROM w, v_usage_v1 u JOIN v_tasks_v1 t ON t.task_id=u.task_id " +
		"WHERE u.at>=w.a AND u.at<w.b AND t.project_key=w.p GROUP BY u.model ORDER BY cost DESC, model"}
)

// Review writes one project's merged work, waits, rework and spend.
func Review(out io.Writer, rec Record, project string, w Window, top int, extra []string) error {
	found, err := rec(qProject, project)
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return fmt.Errorf("the record has no project with key %q", project)
	}
	closedIn := append([]string{project}, w.params()...)
	happenedIn := append(w.params(), project)
	answers := map[string][]Row{}
	for _, q := range []struct {
		query  Query
		params []string
		paged  bool
	}{
		{qMerged, closedIn, true}, {qClosed, closedIn, false}, {qWaits, closedIn, false},
		{qWaiters, closedIn, true},
		{qRework, happenedIn, true}, {qReplies, happenedIn, true}, {qProjectSpend, happenedIn, false},
	} {
		var rows []Row
		if q.paged {
			rows, err = everyRow(rec, q.query, pageRows, q.params...)
		} else {
			rows, err = rec(q.query, q.params...)
		}
		if err != nil {
			return err
		}
		answers[q.query.Name] = rows
	}

	var d toon.Doc
	d.Field("project", fmt.Sprintf("%s (%s)", found[0].Str("name"), project))
	d.Field("window", w.String())
	d.Field("usd", "the app's estimates; null marks usage it has no price for, counted in tokens only")

	merged := answers[qMerged.Name]
	var mergedCost float64
	var rows [][]any
	for _, m := range merged {
		mergedCost += m.Num("cost")
		closed := time.UnixMilli(int64(m.Num("closed_at"))).UTC().Format("2006-01-02")
		row := []any{m.Str("key"), usd(m), m.Str("title")}
		rows = append(rows, withExtra(row, extra, column{"closed", closed}, column{"rigor", m.Str("rigor")}))
	}
	d.Field("merged_total", fmt.Sprintf("%d tasks merged; they cost %.2f USD in all", len(merged), mergedCost))
	d.Table("merged", "0 tasks merged in this window", withNames([]string{"task", "usd", "title"}, extra, "closed", "rigor"), rows)

	rows = nil
	for _, c := range answers[qClosed.Name] {
		rows = append(rows, []any{c.Str("reason"), int(c.Num("n"))})
	}
	d.Table("closed", "0 tasks closed in this window", []string{"closing", "tasks"}, rows)

	rows = nil
	for _, l := range answers[qWaits.Name] {
		rows = append(rows, []any{l.Str("lane"), tenths(l.Num("minutes") / 60), int(l.Num("tasks"))})
	}
	d.Table("waits", "0 waits for tasks closed in this window", []string{"lane", "hours", "tasks"}, rows)

	waiters := answers[qWaiters.Name]
	rows = nil
	for _, l := range waiters[:min(top, len(waiters))] {
		rows = append(rows, []any{l.Str("key"), tenths(l.Num("minutes") / 60)})
	}
	ranked(&d, "longest_waits", "tasks that waited on checks, review, merging, the line or the captain", len(waiters), []string{"task", "hours"}, rows)

	writeRework(&d, answers[qRework.Name], answers[qReplies.Name], top, extra)

	var tokens, cost float64
	rows = nil
	for _, s := range answers[qProjectSpend.Name] {
		rows = append(rows, []any{s.Str("model"), int(s.Num("tasks")), millions(s.Num("tokens")), usd(s)})
		tokens += s.Num("tokens")
		cost += s.Num("cost")
	}
	d.Table("spend", "0 models with spend in this window", []string{"model", "tasks", "tokens", "usd"}, rows)
	// A task can use several models, so the task column has no total.
	d.Object("spend_total", func() {
		d.Field("tokens", millions(tokens))
		d.Field("usd", cents(cost))
	})
	_, err = io.WriteString(out, d.String())
	return err
}

func tenths(n float64) float64 { return math.Round(n*10) / 10 }
