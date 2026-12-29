// The intent under test, as asked for the store numbers: the daily store read
// saves, per app, the testers who have it installed from TestFlight as ours
// (internal testers and the addresses confirmed in the settings file) and
// others, counts only; and a failed numbers read keeps the last value and date
// and never marks reviews or versions unread.
//
// asc-testflight-testers.json and -groups.json are captured from asc 7.19.2,
// with identifiers, people and devices replaced.
package fmoutside

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/outside"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

func testersOf(t *testing.T, s outside.Snapshot, app string) outside.Testers {
	t.Helper()
	n := listingOf(t, s, app, "App Store").Numbers
	if n == nil || n.Testers == nil {
		t.Fatalf("no testers for %s: %+v", app, n)
	}
	return *n.Testers
}

func TestSaveCountsInstalledTestersAsOursOrOthers(t *testing.T) {
	f, _ := withSources(t)
	s := snapshot(t, 0)
	// The internal tester is ours; the public link's and the invited one are not.
	if got := testersOf(t, s, "Alpha"); got.Ours != 1 || got.Others != 2 {
		t.Errorf("%+v", got)
	}

	// The settings' case need not be Apple's.
	cfg := settingstest.Example()
	cfg.Stores.OurTesters = []string{"Invited@Example.org"}
	settingstest.Write(t, f.dir, cfg)
	s = snapshot(t, 0)
	if got := testersOf(t, s, "Alpha"); got.Ours != 2 || got.Others != 1 {
		t.Errorf("%+v", got)
	}

	// Only an installed app counts.
	f.write("asc_testflight_testers_list.stdout", strings.Replace(captured(t, "asc-testflight-testers.json"), `"state": "INSTALLED"`, `"state": "ACCEPTED"`, 1))
	s = snapshot(t, 0)
	if got := testersOf(t, s, "Alpha"); got.Ours != 1 || got.Others != 1 {
		t.Errorf("%+v", got)
	}

	saved, err := os.ReadFile(filepath.Join(f.dir, "Library", "Application Support", "fm-stores", "snapshot.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"@example.org", "tester-", "Tester"} {
		if strings.Contains(string(saved), who) {
			t.Errorf("the snapshot names a tester: %s", who)
		}
	}
}

func TestAFailedTesterReadKeepsTheLastCountAndIsRetriedAlone(t *testing.T) {
	f, w := withSources(t)
	now := time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC)
	k := clockKeeper(t, &now)
	first := fullRead(t, k)

	now = now.Add(24 * time.Hour)
	f.write("asc_testflight_testers_list_1000000001.stderr", "asc: Error: forbidden for pat.tester@example.org")
	failed := fullRead(t, k)
	n := listingOf(t, failed, "Alpha", "App Store").Numbers
	if n.State != "unread" || n.Why == "" || strings.Contains(n.Why, "pat.tester") {
		t.Errorf("%+v", n)
	}
	was, kept := testersOf(t, first, "Alpha"), testersOf(t, failed, "Alpha")
	if kept != was || kept.ReadAt != "2026-12-01T07:00:00Z" {
		t.Errorf("kept %+v, was %+v", kept, was)
	}
	// Nothing else reads as failed.
	if got := failed.Unread() - first.Unread(); got != 1 {
		t.Errorf("%d more unread", got)
	}
	l := listingOf(t, failed, "Alpha", "App Store")
	for _, src := range l.Sources {
		if src.State != "read" {
			t.Errorf("%+v", src)
		}
	}
	if l.State != "read" || l.Versions.State != "read" {
		t.Errorf("status %q, versions %q", l.State, l.Versions.State)
	}

	now = now.Add(5 * time.Minute)
	if err := os.Remove(filepath.Join(f.dir, "asc_testflight_testers_list_1000000001.stderr")); err != nil {
		t.Fatal(err)
	}
	s, made := retried(t, k, f, w)
	equal(t, made, "asc testflight groups list --app 1000000001 --paginate --output json\n"+
		"asc testflight testers list --app 1000000001 --include betaGroups --paginate --output json\n")
	if got := testersOf(t, s, "Alpha"); got.ReadAt != "2026-12-02T07:05:00Z" {
		t.Errorf("%+v", got)
	}

	// The text says which read failed and why, and still shows what is kept.
	f.write("asc_testflight_testers_list_1000000001.stderr", "asc: Error: forbidden")
	out := runStores(t, 1, "--save")
	if !strings.Contains(out, `Alpha,App Store,unread,"","","",1,2,`) || !strings.Contains(out, "forbidden") {
		t.Error(out)
	}
}

func installsURL(pkg string) string {
	return objects + "?prefix=stats%2Finstalls%2Finstalls_" + pkg + "_"
}

func visitorsURL(pkg string) string {
	return objects + "?prefix=stats%2Fstore_performance%2Fstore_performance_" + pkg + "_"
}

// reports gives a package's two months of one report, under the names Google
// gives them.
func reports(t *testing.T, w *web, list, folder, pkg, suffix, fixture string) {
	t.Helper()
	var names []string
	for _, month := range []string{"202611", "202612"} {
		name := "stats/" + folder + "/" + folder + "_" + pkg + "_" + month + suffix
		names = append(names, `{"name":"`+name+`"}`)
		w.body[objects+"/"+url.PathEscape(name)+"?alt=media"] = utf16CSV(captured(t, fixture+"-"+month+".csv"))
	}
	w.body[list] = `{"kind":"storage#objects","items":[` + strings.Join(names, ",") + `]}`
}

func withReports(t *testing.T) (fixture, *web) {
	t.Helper()
	f, w, _ := withPlay(t)
	const pkg = "com.example.alpha"
	reports(t, w, installsURL(pkg), "installs", pkg, "_overview.csv", "play-installs")
	reports(t, w, visitorsURL(pkg), "store_performance", pkg, "_country.csv", "play-visitors")
	return f, w
}

func numbersOf(t *testing.T, s outside.Snapshot, app string) string {
	t.Helper()
	n := listingOf(t, s, app, "Google Play").Numbers
	if n == nil {
		t.Fatalf("no numbers for %s", app)
	}
	raw, err := json.Marshal([]any{n.State, n.NewDevices, n.PageVisitors, n.ActiveDevices})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "\n"
}

func TestSaveKeepsEachPlayAppsDevicesAndVisitors(t *testing.T) {
	withReports(t)
	now := time.Date(2026, 12, 28, 7, 0, 0, 0, time.UTC)
	k := clockKeeper(t, &now)
	s := fullRead(t, k)
	// The 28 days end on the reports' newest date and leave 26 November out.
	const at = `"from":"2026-11-27","to":"2026-12-24","read_at":"2026-12-28T07:00:00Z"`
	equal(t, numbersOf(t, s, "Alpha"), `["read",{"value":9,`+at+`},{"value":10,`+at+`},{"value":6,"to":"2026-12-24","read_at":"2026-12-28T07:00:00Z"}]`+"\n")
	// An app with no report yet has no number, which is not a failed read.
	equal(t, numbersOf(t, s, "Beta"), `["read",null,null,null]`+"\n")
}

func TestAFailedReportKeepsItsLastNumbersWithTheirDate(t *testing.T) {
	_, w := withReports(t)
	now := time.Date(2026, 12, 28, 7, 0, 0, 0, time.UTC)
	k := clockKeeper(t, &now)
	first := fullRead(t, k)
	const visitors = `{"value":10,"from":"2026-11-27","to":"2026-12-24","read_at":"2026-12-28T07:00:00Z"}`

	now = now.Add(24 * time.Hour)
	w.status[visitorsURL("com.example.alpha")] = http.StatusForbidden
	w.body[visitorsURL("com.example.alpha")] = captured(t, "play-reports-refused.json")
	s := fullRead(t, k)
	got := numbersOf(t, s, "Alpha")
	if !strings.HasPrefix(got, `["unread",{"value":9,"from":"2026-11-27","to":"2026-12-24","read_at":"2026-12-29T07:00:00Z"},`+visitors) {
		t.Error(got)
	}
	l := listingOf(t, s, "Alpha", "Google Play")
	if why := l.Numbers.Why; !strings.HasPrefix(why, "the store performance reports: Google answered HTTP 403: [email removed]") {
		t.Error(why)
	}
	for _, src := range l.Sources {
		if src.State != "read" {
			t.Errorf("%+v", src)
		}
	}
	if l.Versions.State != "read" || s.Unread() != first.Unread()+1 {
		t.Errorf("versions %q, %d unread after %d", l.Versions.State, s.Unread(), first.Unread())
	}

	// Without the installs report the 28 days have no known end, so the
	// visitors are kept too. A changed layout is a failure, not a zero.
	now = now.Add(24 * time.Hour)
	delete(w.status, visitorsURL("com.example.alpha"))
	reports(t, w, visitorsURL("com.example.alpha"), "store_performance", "com.example.alpha", "_country.csv", "play-visitors")
	month := objects + "/" + url.PathEscape("stats/installs/installs_com.example.alpha_202612_overview.csv") + "?alt=media"
	w.body[month] = utf16CSV(edit(t, captured(t, "play-installs-202612.csv"), "Active Device Installs", "Active installs"))
	s = fullRead(t, k)
	got = numbersOf(t, s, "Alpha")
	if !strings.HasPrefix(got, `["unread",{"value":9,"from":"2026-11-27","to":"2026-12-24","read_at":"2026-12-29T07:00:00Z"},`+visitors+`,{"value":6,"to":"2026-12-24","read_at":"2026-12-29T07:00:00Z"}]`) {
		t.Error(got)
	}
	if why := listingOf(t, s, "Alpha", "Google Play").Numbers.Why; !strings.Contains(why, `no "Active Device Installs" column`) {
		t.Error(why)
	}
}
