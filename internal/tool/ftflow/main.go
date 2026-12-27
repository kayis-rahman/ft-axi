// Package ftflow is `ft-axi flow`, which records the Google Flow credit balance
// a person or a crew saw. It opens no browser and asks no service.
package ftflow

import (
	"errors"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/flowcredits"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Spec is the tool's command table. It has no old name.
var Spec = axi.Tool{
	Description: "Record the Google Flow credit balance seen for an account. It opens no browser.",
	Commands: []*axi.Command{
		{Name: "record", Args: "<account>", Min: 1, Max: 1,
			Summary: "keep the balance seen for one account, replacing an older one; record it while Flow is\nopen for work, never by a visit made only to read it",
			Flags: []axi.Flag{
				{Name: "daily", Value: "<credits>", Def: 0, Help: "daily credits left (required)"},
				{Name: "monthly", Value: "<credits>", Def: 0, Help: "monthly credits left (required)"},
				{Name: "billing-day", Value: "<1-31>", Def: 0, Help: "day of the month the monthly credits return (required the first\n                       time for an account, then kept)"},
				{Name: "seen", Value: "<time>", Def: "", Help: "when the balance was seen, as 2006-01-02T15:04:05Z07:00\n                       (default: now)"},
			},
			Examples: []string{"{} record main --daily 50 --monthly 980 --billing-day 14", "{} record main --daily 30 --monthly 980"}},
	},
	Notes: `The readings are kept in ~/.local/state/ft-axi/flow-credits.json.
`,
	Live: live,
}

var fields = []string{"account", "daily", "monthly", "billing_day", "seen"}

func row(account string, r flowcredits.Reading) []any {
	return []any{account, r.Daily, r.Monthly, r.BillingDay, r.Seen.Format(time.RFC3339)}
}

func live(d *toon.Doc) {
	accounts, err := flowcredits.Read()
	if err != nil {
		d.Field("flow_credits", "unreadable: "+err.Error())
		return
	}
	var rows [][]any
	for _, account := range slices.Sorted(maps.Keys(accounts)) {
		rows = append(rows, row(account, accounts[account]))
	}
	d.Table("flow_credits", "0 recorded", fields, rows)
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	os.Exit(command(args, time.Now(), os.Stdout))
}

func command(args []string, now time.Time, out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	account := call.Args[0]
	reading, err := parse(call, account, now)
	if err != nil {
		return axi.Fail(out, err)
	}
	kept, recorded, err := flowcredits.Record(account, reading)
	if errors.Is(err, flowcredits.ErrNoBillingDay) {
		err = axi.Usagef("--billing-day is required: %v", err).With("Run `" + Spec.Name() + " record <account> --daily <n> --monthly <n> --billing-day <1-31>`")
	}
	if err != nil {
		return axi.Fail(out, err)
	}
	var d toon.Doc
	if recorded {
		d.Table("recorded", "", fields, [][]any{row(account, kept)})
	} else {
		d.Field("unchanged", "a reading seen later is already kept")
		d.Table("kept", "", fields, [][]any{row(account, kept)})
	}
	if _, err := io.WriteString(out, d.String()); err != nil {
		return 1
	}
	return 0
}

func parse(call *axi.Call, account string, now time.Time) (flowcredits.Reading, error) {
	r := flowcredits.Reading{
		Daily:      call.Int("daily"),
		Monthly:    call.Int("monthly"),
		BillingDay: call.Int("billing-day"),
		Seen:       now.Truncate(time.Second),
	}
	if strings.TrimSpace(account) == "" {
		return r, axi.Usagef("the account is empty")
	}
	for _, name := range []string{"daily", "monthly"} {
		if !call.Given(name) {
			return r, axi.Usagef("--%s is required", name)
		}
		if call.Int(name) < 0 {
			return r, axi.Usagef("--%s cannot be below 0", name)
		}
	}
	if call.Given("billing-day") && (r.BillingDay < 1 || r.BillingDay > 31) {
		return r, axi.Usagef("--billing-day is a day of the month, 1 to 31")
	}
	if call.Given("seen") {
		seen, err := time.Parse(time.RFC3339, call.String("seen"))
		if err != nil {
			return r, axi.Usagef("--seen %q is not a time such as 2006-01-02T15:04:05Z", call.String("seen"))
		}
		// A future time would make every later reading look older.
		if seen.After(now) {
			return r, axi.Usagef("--seen is in the future")
		}
		r.Seen = seen
	}
	return r, nil
}
