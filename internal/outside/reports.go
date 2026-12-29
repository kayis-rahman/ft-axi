package outside

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// numbersDays is the span the sums of new devices and page visitors cover.
const numbersDays = 28

// reportNames lists the account's reports under prefix that end in suffix,
// oldest month first.
func reportNames(ctx context.Context, token, bucket, prefix, suffix string) ([]string, error) {
	if bucket == "" {
		return nil, errors.New("stores play_reports_bucket is not set")
	}
	objects := storageAPI + url.PathEscape(bucket) + "/o"
	query := url.Values{"prefix": {prefix}}
	var names []string
	for {
		body, err := playDo(ctx, http.MethodGet, objects+"?"+query.Encode(), token, nil)
		if err != nil {
			return nil, err
		}
		var list struct {
			Kind  string `json:"kind"`
			Next  string `json:"nextPageToken"`
			Items []struct {
				Name string `json:"name"`
			} `json:"items"`
		}
		// An empty list has no items, so the kind is what tells it from another
		// answer.
		if err := json.Unmarshal(body, &list); err != nil || list.Kind != "storage#objects" {
			return nil, errors.New("the answer is not understood")
		}
		for _, o := range list.Items {
			if strings.HasSuffix(o.Name, suffix) {
				names = append(names, o.Name)
			}
		}
		if list.Next == "" {
			break
		}
		query.Set("pageToken", list.Next)
	}
	// Names differ only in their YYYYMM.
	slices.Sort(names)
	return names, nil
}

func reportBody(ctx context.Context, token, bucket, name string) ([]byte, error) {
	return playDo(ctx, http.MethodGet, storageAPI+url.PathEscape(bucket)+"/o/"+url.PathEscape(name)+"?alt=media", token, nil)
}

// readReport reads one monthly CSV, which Google writes in UTF-16, as a row per
// line keyed by column, and says when one of the columns is missing.
func readReport(raw []byte, columns ...string) ([]map[string]string, error) {
	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(raw, []byte{0xff, 0xfe}):
		order = binary.LittleEndian
	case bytes.HasPrefix(raw, []byte{0xfe, 0xff}):
		order = binary.BigEndian
	default:
		return nil, errors.New("the report is not UTF-16")
	}
	units := make([]uint16, (len(raw)-2)/2)
	for i := range units {
		units[i] = order.Uint16(raw[2+2*i:])
	}
	lines, err := csv.NewReader(strings.NewReader(string(utf16.Decode(units)))).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, errors.New("the report has no header")
	}
	for _, name := range columns {
		if !slices.Contains(lines[0], name) {
			return nil, fmt.Errorf("the report has no %q column: its layout changed", name)
		}
	}
	rows := make([]map[string]string, len(lines)-1)
	for i, line := range lines[1:] {
		rows[i] = map[string]string{}
		for c, name := range lines[0] {
			rows[i][name] = line[c]
		}
	}
	return rows, nil
}

// day is one day's figures from a report.
type day struct {
	date   string
	values []int
}

// reportDays reads the two newest months of a report, which hold numbersDays,
// and returns the named columns of each line.
func reportDays(ctx context.Context, token, bucket, prefix, suffix string, columns ...string) ([]day, error) {
	names, err := reportNames(ctx, token, bucket, prefix, suffix)
	if err != nil {
		return nil, err
	}
	var days []day
	for _, name := range names[max(0, len(names)-2):] {
		body, err := reportBody(ctx, token, bucket, name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		rows, err := readReport(body, append([]string{"Date"}, columns...)...)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, row := range rows {
			d := day{date: row["Date"]}
			if _, err := time.Parse(time.DateOnly, d.date); err != nil {
				return nil, fmt.Errorf("%s: a line has no date: the report's layout changed", name)
			}
			for _, column := range columns {
				n, err := strconv.Atoi(row[column])
				if err != nil {
					return nil, fmt.Errorf("%s: %q is not a number: the report's layout changed", name, column)
				}
				d.values = append(d.values, n)
			}
			days = append(days, d)
		}
	}
	return days, nil
}

// sum adds up the first column over the numbersDays that end on to.
func sum(days []day, to string) *Count {
	end, _ := time.Parse(time.DateOnly, to)
	c := &Count{From: end.AddDate(0, 0, 1-numbersDays).Format(time.DateOnly), To: to}
	for _, d := range days {
		if d.date >= c.From && d.date <= c.To {
			c.Value += d.values[0]
		}
	}
	return c
}

// playNumbers reads the new and installed active devices from the installs
// reports, and the store page's visitors from the store performance reports.
// Google writes them days late, and leaves out a day with nothing to say, so
// the newest date in either report ends the sums of both.
func playNumbers(ctx context.Context, token playToken, bucket, pkg string) *Numbers {
	n := &Numbers{State: stateRead}
	if token.err != nil {
		n.failed(token.err)
		return n
	}
	installs, installsErr := reportDays(ctx, token.value, bucket, "stats/installs/installs_"+pkg+"_", "_overview.csv",
		"Daily Device Installs", "Active Device Installs")
	if installsErr != nil {
		n.failed(fmt.Errorf("the installs reports: %w", installsErr))
	}
	visits, visitsErr := reportDays(ctx, token.value, bucket, "stats/store_performance/store_performance_"+pkg+"_", "_country.csv",
		"Store listing visitors")
	if visitsErr != nil {
		n.failed(fmt.Errorf("the store performance reports: %w", visitsErr))
	}
	var to, active string
	for _, d := range installs {
		if d.date > active {
			active = d.date
			n.ActiveDevices = &Count{Value: d.values[1], To: d.date}
		}
	}
	for _, d := range slices.Concat(installs, visits) {
		to = max(to, d.date)
	}
	if len(installs) > 0 {
		n.NewDevices = sum(installs, to)
	}
	// Without the installs reports the end of the span is not known.
	if len(visits) > 0 && installsErr == nil {
		n.PageVisitors = sum(visits, to)
	}
	return n
}
