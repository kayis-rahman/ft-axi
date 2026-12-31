// The intent under test, as asked of the daily outside-wait check: read this
// month's GitHub billing usage, warn once at 50% and once at 80% of the storage
// (GB-hours) and private-repository minutes allowances, name the repository
// using most, and change nothing on GitHub.
//
// testdata holds a real December 2026 usage report and public repository list,
// read with gh-axi 0.1.58, with every repository renamed. Its rows are in date
// order, so the first rows of it are the report as it stood earlier that month.
// The expected figures are totals of the rows of the app- repositories.
package fmoutside

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/outside"
)

const usageList = `{"waits":[
 {"name":"GitHub allowance","kind":"gh-usage","owner":"owner","minutes":2000,"storage_gb":0.5}
]}`

func usageSetup(t *testing.T, rows int) fixture {
	t.Helper()
	f := setup(t)
	f.write("waits.json", usageList)
	f.write("gh-axi-public.stdout", captured(t, "gh-axi-public-repos.tsv"))
	f.usage(rows)
	at(t, time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC))
	return f
}

// usage answers the billing read with the report's first rows, or all of it.
func (f fixture) usage(rows int) {
	f.t.Helper()
	lines := strings.SplitAfter(captured(f.t, "gh-axi-usage.tsv"), "\n")
	if rows > 0 {
		lines = lines[:rows]
	}
	f.write("gh-axi-usage.stdout", strings.Join(lines, ""))
}

func at(t *testing.T, when time.Time) {
	t.Cleanup(func() { outside.Now = time.Now })
	outside.Now = func() time.Time { return when }
}

func warned(rows ...string) string {
	out := fmt.Sprintf("count: %d changes in 1 waits\nchanges[%d]{name,now,was}:\n", len(rows), len(rows))
	for _, r := range rows {
		out += "  GitHub allowance,\"" + r + "\",\"\"\n"
	}
	return out
}

const (
	minutes80 = "private-repository Actions minutes passed 80%: 2005 of 2000 Linux minutes used (100%), most by app-b with 1229, resets 1 Jan"
	storage50 = "Actions and Packages storage passed 50%: 267 of 372 GB-hours used (72%), most by app-a with 169, resets 1 Jan"
	storage80 = "Actions and Packages storage passed 80%: 373 of 372 GB-hours used (100%), most by app-a with 199, resets 1 Jan"
)

func TestWarnsOnceAtEachStepOfAnAllowance(t *testing.T) {
	f := usageSetup(t, 160)
	equal(t, f.check(0), warned(minutes80, storage50))
	equal(t, f.check(0), "")
	f.usage(0)
	equal(t, f.check(0), warned(storage80))
	equal(t, f.check(0), "")
}

func TestSaysNothingBelowHalfAnAllowance(t *testing.T) {
	f := usageSetup(t, 20)
	equal(t, f.check(0), "")
}

func TestWarnsAgainInANewMonth(t *testing.T) {
	f := usageSetup(t, 160)
	f.check(0)
	at(t, time.Date(2027, 1, 30, 9, 0, 0, 0, time.UTC))
	equal(t, f.check(0), warned(
		strings.Replace(minutes80, "1 Jan", "1 Feb", 1),
		strings.Replace(storage50, "1 Jan", "1 Feb", 1)))
}

// Only reads: two API paths, neither with a method or a field to send.
func TestReadsOnlyTheBillingReportAndThePublicRepositories(t *testing.T) {
	f := usageSetup(t, 0)
	f.check(0)
	equal(t, f.calls(), `gh-axi api users/owner/settings/billing/usage?year=2026&month=12 --full --jq .usageItems[] | [.product, .sku, .unitType, .quantity, .grossAmount, .repositoryName // ""] | @tsv`+"\n"+
		"gh-axi api users/owner/repos?per_page=100 --full --jq .[] | [.name] | @tsv --paginate\n")
}

func TestAnUnreadReportKeepsWhatWasSaid(t *testing.T) {
	f := usageSetup(t, 160)
	f.check(0)
	f.write("gh-axi.fail", captured(t, "gh-axi-not-found.txt"))
	if out := f.check(1); !strings.Contains(out, "gh auth refresh -h github.com -s user") {
		t.Errorf("printed: %s", out)
	}
	f.remove("gh-axi.fail")
	equal(t, f.check(0), "")
}

func TestRefusesAnAllowanceWithoutItsAmounts(t *testing.T) {
	f := usageSetup(t, 0)
	f.write("waits.json", edit(t, usageList, `,"storage_gb":0.5`, ""))
	if out := f.check(1); !strings.Contains(out, "gh-usage takes owner, minutes and storage_gb") {
		t.Errorf("printed: %s", out)
	}
}
