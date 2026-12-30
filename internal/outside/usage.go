package outside

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/ci"
)

const kindUsage = "gh-usage"

// Now is the clock that picks the billing month; tests set it.
var Now = time.Now

// warnAt are the percentages of an allowance that are said, highest first.
var warnAt = []int{80, 50}

// allowance is how far one of the owner's included amounts has gone.
type allowance struct {
	meter string
	// level is the highest of warnAt reached, 0 for none.
	level int
	text  string
}

// readUsage reads this month's billing usage. GitHub counts months in UTC.
func readUsage(ctx context.Context, w Wait) (reading, error) {
	now := Now().UTC()
	rows, err := apiLines(ctx, fmt.Sprintf("users/%s/settings/billing/usage?year=%d&month=%d", url.PathEscape(w.Owner), now.Year(), int(now.Month())),
		`.usageItems[] | [.product, .sku, .unitType, .quantity, .grossAmount, .repositoryName // ""] | @tsv`, 6)
	if err != nil {
		// GitHub answers 404, not 403, to a sign-in that may not read billing.
		if strings.Contains(err.Error(), "HTTP 404") {
			err = fmt.Errorf("%w; the gh sign-in likely lacks the user scope, add it with: gh auth refresh -h github.com -s user", err)
		}
		return reading{}, err
	}
	items := make([]ci.UsageItem, len(rows))
	for i, x := range rows {
		quantity, err := strconv.ParseFloat(x[3], 64)
		if err != nil {
			return reading{}, fmt.Errorf("gh-axi output: %w", err)
		}
		gross, err := strconv.ParseFloat(x[4], 64)
		if err != nil {
			return reading{}, fmt.Errorf("gh-axi output: %w", err)
		}
		items[i] = ci.UsageItem{Product: x[0], SKU: x[1], Unit: x[2], Quantity: quantity, Gross: gross, Repo: x[5]}
	}
	// This list holds only public repositories, so one that was renamed or is
	// not listed still counts.
	names, err := apiLines(ctx, "users/"+url.PathEscape(w.Owner)+"/repos?per_page=100", ".[] | [.name] | @tsv", 1, "--paginate")
	if err != nil {
		return reading{}, err
	}
	public := map[string]bool{}
	for _, n := range names {
		public[n[0]] = true
	}
	u := ci.CountUsage(items, public)

	// The plan states storage as a size held all month, billed by the hour.
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	next := month.AddDate(0, 1, 0)
	gbHours := w.StorageGB * next.Sub(month).Hours()

	r := reading{Month: month.Format("2006-01")}
	add := func(meter, label, unit, repo string, used, limit, most float64) {
		a := allowance{meter: meter}
		for _, level := range warnAt {
			if used*100 >= limit*float64(level) {
				a.level = level
				break
			}
		}
		a.text = fmt.Sprintf("%s passed %d%%: %.0f of %.0f %s used (%.0f%%)", label, a.level, used, limit, unit, used*100/limit)
		if repo != "" {
			a.text += fmt.Sprintf(", most by %s with %.0f", repo, most)
		}
		a.text += ", resets " + next.Format("2 Jan")
		r.allowances = append(r.allowances, a)
	}
	add("minutes", "private-repository Actions minutes", "Linux minutes", u.MinutesRepo, float64(u.Minutes), float64(w.Minutes), float64(u.RepoMinutes))
	add("storage", "Actions and Packages storage", "GB-hours", u.GBHoursRepo, u.GBHours, gbHours, u.RepoGBHoursTotal)
	return r, nil
}

// warn says each allowance that reached a higher percentage than any said this
// month, and returns what to keep so that it is not said again.
func warn(name string, old, now reading) (keep reading, changes []Change) {
	keep = reading{Month: now.Month, Warned: map[string]int{}}
	if old.Month == now.Month {
		for meter, level := range old.Warned {
			keep.Warned[meter] = level
		}
	}
	for _, a := range now.allowances {
		if a.level > keep.Warned[a.meter] {
			keep.Warned[a.meter] = a.level
			changes = append(changes, Change{Name: name, Now: a.text})
		}
	}
	return keep, changes
}
