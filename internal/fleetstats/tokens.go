package fleetstats

import (
	"fmt"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Window is the span the figures cover: from Since up to, not including,
// Until.
type Window struct{ Since, Until time.Time }

func (w Window) params() []string {
	return []string{strconv.FormatInt(w.Since.UnixMilli(), 10), strconv.FormatInt(w.Until.UnixMilli(), 10)}
}

func (w Window) String() string {
	return w.Since.UTC().Format("2006-01-02 15:04") + " to " + w.Until.UTC().Format("2006-01-02 15:04") + " UTC"
}

const tokenSum = "sum(coalesce(u.input,0)+coalesce(u.output,0)+coalesce(u.cache_read,0)+coalesce(u.cache_write,0))"

// firstMateID is the task_id the record gives the first mate's own usage.
const firstMateID = "firstmate"

var (
	qModels = Query{"models", "SELECT u.model model, " + tokenSum + " tokens, sum(u.cost) cost, sum(u.task_id='" + firstMateID + "') fm_rows, " +
		"sum(CASE WHEN u.task_id='" + firstMateID + "' THEN coalesce(u.input,0)+coalesce(u.output,0)+coalesce(u.cache_read,0)+coalesce(u.cache_write,0) ELSE 0 END) fm_tokens, " +
		"sum(CASE WHEN u.task_id='" + firstMateID + "' THEN u.cost ELSE 0 END) fm_cost " +
		"FROM v_usage_v1 u WHERE u.at>=? AND u.at<? GROUP BY u.model ORDER BY cost DESC, model"}
	qTaskSpend = Query{"task spend", "SELECT u.task_id task_id, u.key key, u.model model, " + tokenSum + " tokens, sum(u.cost) cost " +
		"FROM v_usage_v1 u WHERE u.at>=? AND u.at<? GROUP BY u.task_id, u.model ORDER BY cost DESC, key, model LIMIT ? OFFSET ?"}
	qTaskIDs = Query{"task list", "SELECT u.task_id task_id, max(u.key) key FROM v_usage_v1 u " +
		"WHERE u.at>=? AND u.at<? AND u.task_id<>'" + firstMateID + "' GROUP BY u.task_id ORDER BY u.task_id LIMIT ? OFFSET ?"}
	qReportTotals = Query{"report totals", "SELECT count(*) reports, count(DISTINCT key) tasks FROM v_task_events_v1 " +
		"WHERE kind='report' AND at>=? AND at<?"}
	qReports = Query{"reports", "SELECT key, count(*) reports FROM v_task_events_v1 " +
		"WHERE kind='report' AND at>=? AND at<? GROUP BY key ORDER BY reports DESC, key LIMIT ?"}
)

// pageRows is how many rows a query with one row per task asks for at a
// time. The record cuts an answer at 2,000 rows or 256 KB.
const pageRows = 500

// everyRow reads a query that ends in LIMIT ? OFFSET ? page by page.
func everyRow(rec Record, q Query, size int, params ...string) ([]Row, error) {
	var all []Row
	for {
		rows, err := rec(q, append(params[:len(params):len(params)], strconv.Itoa(size), strconv.Itoa(len(all)))...)
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
		if len(rows) < size {
			return all, nil
		}
	}
}

// taskDir is a task id that is safe to use as a folder name.
var taskDir = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Tokens writes spend by model and task, the first mate's cost by wake kind,
// pictures read and reports per task. data is the app's data folder; top
// bounds each list; extra names columns left out by default.
func Tokens(out io.Writer, rec Record, data string, w Window, top int, extra []string) error {
	models, err := rec(qModels, w.params()...)
	if err != nil {
		return err
	}
	spend, err := everyRow(rec, qTaskSpend, pageRows, w.params()...)
	if err != nil {
		return err
	}
	tasks, err := everyRow(rec, qTaskIDs, pageRows, w.params()...)
	if err != nil {
		return err
	}
	reportTotals, err := rec(qReportTotals, w.params()...)
	if err != nil {
		return err
	}
	reports, err := rec(qReports, append(w.params(), strconv.Itoa(top))...)
	if err != nil {
		return err
	}
	wakes, err := FirstMateWakes(filepath.Join(data, "firstmate", "claude"), w.Since, w.Until)
	if err != nil {
		return err
	}

	type pictures struct {
		key string
		n   int
	}
	var pics []pictures
	logged, total, withPictures := 0, 0, 0
	for _, t := range tasks {
		id := t.Str("task_id")
		if !taskDir.MatchString(id) {
			continue
		}
		n, found, err := PicturesRead(filepath.Join(data, "crewmates", id, "sessions"), w.Since, w.Until)
		if err != nil {
			return err
		}
		if found {
			logged++
		}
		if n > 0 {
			withPictures++
			total += n
			pics = append(pics, pictures{t.Str("key"), n})
		}
	}
	sort.Slice(pics, func(i, j int) bool {
		if pics[i].n != pics[j].n {
			return pics[i].n > pics[j].n
		}
		return pics[i].key < pics[j].key
	})

	var d toon.Doc
	d.Field("window", w.String())
	d.Field("usd", "the app's estimates; null marks usage it has no price for, counted in tokens only")

	var tokens, cost, fmTokens, fmCost float64
	var rows [][]any
	for _, m := range models {
		rows = append(rows, []any{m.Str("model"), millions(m.Num("tokens")), usd(m)})
		tokens += m.Num("tokens")
		cost += m.Num("cost")
		fmTokens += m.Num("fm_tokens")
		fmCost += m.Num("fm_cost")
	}
	d.Table("models", "0 models with spend in this window", []string{"model", "tokens", "usd"}, rows)
	d.Object("total", func() {
		d.Field("tokens", millions(tokens))
		d.Field("usd", cents(cost))
	})
	d.Object("first_mate", func() {
		d.Field("tokens", millions(fmTokens))
		d.Field("usd", cents(fmCost))
	})

	rows = nil
	for _, s := range spend[:min(top, len(spend))] {
		key := s.Str("key")
		if key == "" {
			key = s.Str("task_id")
		}
		rows = append(rows, []any{key, s.Str("model"), millions(s.Num("tokens")), usd(s)})
	}
	ranked(&d, "task_spend", "task and model pairs with spend", len(spend), []string{"task", "model", "tokens", "usd"}, rows)

	var logTokens int64
	kinds := make([]string, 0, len(wakes))
	for k, wk := range wakes {
		kinds = append(kinds, k)
		logTokens += wk.Tokens
	}
	sort.Slice(kinds, func(i, j int) bool {
		if wakes[kinds[i]].Tokens != wakes[kinds[j]].Tokens {
			return wakes[kinds[i]].Tokens > wakes[kinds[j]].Tokens
		}
		return kinds[i] < kinds[j]
	})
	rows = nil
	for _, k := range kinds {
		wk := wakes[k]
		share := ratio(float64(wk.Tokens), float64(logTokens))
		row := []any{k, wk.Wakes, millions(float64(wk.Tokens)), cents(share * fmCost)}
		rows = append(rows, withExtra(row, extra, column{"calls", wk.Calls}, column{"share", fmt.Sprintf("%.0f%%", 100*share)}))
	}
	d.Table("wakes", "0 first mate wakes in the logs for this window", withNames([]string{"kind", "wakes", "tokens", "usd"}, extra, "calls", "share"), rows)
	d.Field("wakes_logged", fmt.Sprintf("the logs here hold %s of the %s first mate tokens in the record (%.0f%%); usd splits the recorded cost by token share",
		millions(float64(logTokens)), millions(fmTokens), 100*ratio(float64(logTokens), fmTokens)))

	d.Field("pictures", fmt.Sprintf("%d pictures read by %d tasks; session logs on this computer cover %d of %d tasks with spend",
		total, withPictures, logged, len(tasks)))
	rows = nil
	for _, p := range pics[:min(top, len(pics))] {
		rows = append(rows, []any{p.key, p.n})
	}
	ranked(&d, "pictures_by_task", "tasks that read pictures", len(pics), []string{"task", "pictures"}, rows)

	var reportTotal, reporting float64
	for _, r := range reportTotals {
		reportTotal, reporting = r.Num("reports"), r.Num("tasks")
	}
	d.Field("reports", fmt.Sprintf("%.0f reports from %d tasks, %.1f per reporting task",
		reportTotal, int(reporting), ratio(reportTotal, reporting)))
	rows = nil
	for _, r := range reports {
		rows = append(rows, []any{r.Str("key"), int(r.Num("reports"))})
	}
	ranked(&d, "reports_by_task", "tasks that reported", int(reporting), []string{"task", "reports"}, rows)
	_, err = io.WriteString(out, d.String())
	return err
}

// ranked writes the top rows of a list and how many it holds in all.
func ranked(d *toon.Doc, key, what string, total int, fields []string, rows [][]any) {
	if len(rows) > 0 {
		d.Field(key+"_count", fmt.Sprintf("%d of %d %s", len(rows), total, what))
	}
	d.Table(key, "0 "+what+" in this window", fields, rows)
}

// column is a value a table has but leaves out unless asked for.
type column struct {
	name  string
	value any
}

func withExtra(row []any, extra []string, columns ...column) []any {
	for _, c := range columns {
		if slices.Contains(extra, c.name) {
			row = append(row, c.value)
		}
	}
	return row
}

func withNames(fields, extra []string, names ...string) []string {
	for _, n := range names {
		if slices.Contains(extra, n) {
			fields = append(fields, n)
		}
	}
	return fields
}

// usd shows a missing price as such, never as nothing spent.
func usd(r Row) any {
	if r["cost"] == nil {
		return nil
	}
	return cents(r.Num("cost"))
}

func cents(n float64) float64 { return math.Round(n*100) / 100 }

func millions(n float64) string { return fmt.Sprintf("%.1fM", n/1e6) }

func ratio(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b
}
