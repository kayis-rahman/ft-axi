// The intent under test, as asked for the store panel: the daily store read
// saves each app's nightly (the newest build sent to testers) and production
// (the version released to the public) from the stores, only reading; Google
// Play is named as pending on a Mac with no Play key. play_test.go covers the
// Play versions read with one.
//
// asc-builds-nightly.json and asc-versions.json are captured from asc 7.19.2,
// with identifiers replaced and unused fields dropped. No app had a released
// version to capture: those entries change the captured version's states,
// number and date to the values Apple's published API specification names.
package fmoutside

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/outside"
)

// versionsAnswer is the captured version list holding one entry for each of
// entries: version, created date and appVersionState, "" for none.
func versionsAnswer(t *testing.T, entries ...[3]string) string {
	t.Helper()
	var list map[string]any
	if err := json.Unmarshal([]byte(captured(t, "asc-versions.json")), &list); err != nil {
		t.Fatal(err)
	}
	one, err := json.Marshal(list["data"].([]any)[0])
	if err != nil {
		t.Fatal(err)
	}
	var data []any
	for _, e := range entries {
		var v map[string]any
		if err := json.Unmarshal(one, &v); err != nil {
			t.Fatal(err)
		}
		at := v["attributes"].(map[string]any)
		at["versionString"], at["createdDate"] = e[0], e[1]
		delete(at, "appVersionState")
		at["appStoreState"] = "READY_FOR_SALE"
		if e[2] != "" {
			at["appVersionState"] = e[2]
		}
		data = append(data, v)
	}
	list["data"] = data
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func versionsOf(t *testing.T, s outside.Snapshot, app, store string) string {
	t.Helper()
	v := listingOf(t, s, app, store).Versions
	if v == nil {
		return "none\n"
	}
	raw, err := json.Marshal([]any{v.State, v.Why, v.Stale, v.Nightly, v.Production})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "\n"
}

const (
	nightly91 = `{"version":"1.0.0","build":"91","date":"2026-12-27T05:58:42-08:00"}`
	playLine  = `["pending","Google Play versions need a Play key",false,null,null]` + "\n"
)

func TestSaveKeepsEachAppsNightlyAndProduction(t *testing.T) {
	f, _ := withSources(t)
	// Beta has released twice. The newer release reports only the old state,
	// the replaced one still reports it too, and a later one is rejected. The
	// summer date's text sorts after the winter one's though it is earlier.
	f.write("asc_versions_list_1000000002.stdout", versionsAnswer(t,
		[3]string{"0.9", "2026-11-01T01:30:00-07:00", "REPLACED_WITH_NEW_VERSION"},
		[3]string{"1.1", "2026-11-01T01:10:00-08:00", ""},
		[3]string{"1.0", "2026-11-01T01:20:00-07:00", "READY_FOR_DISTRIBUTION"},
		[3]string{"1.2", "2026-12-01T00:00:00-08:00", "REJECTED"},
	))
	// Gamma has uploaded nothing.
	f.write("asc_builds_list_1000000003.stdout", `{"data":[],"meta":{"paging":{"total":0,"limit":1}}}`)
	s := snapshot(t, 0)

	// The captured list's only version is rejected, so nothing is released.
	equal(t, versionsOf(t, s, "Alpha", "App Store"), `["read","",false,`+nightly91+`,null]`+"\n")
	equal(t, versionsOf(t, s, "Beta", "App Store"), `["read","",false,`+nightly91+`,{"version":"1.1","build":"80"}]`+"\n")
	equal(t, versionsOf(t, s, "Gamma", "App Store"), `["read","",false,null,null]`+"\n")
	for _, app := range []string{"Alpha", "Beta", "Gamma"} {
		equal(t, versionsOf(t, s, app, "Google Play"), playLine)
	}
	equal(t, versionsOf(t, s, "Beta", "itch.io"), "none\n")
	equal(t, versionsOf(t, s, "Gamma", "TapTap"), "none\n")

	calls, err := os.ReadFile(filepath.Join(f.dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Split(string(calls), "\n")
	for _, want := range []string{
		"asc builds list --app 1000000001 --platform IOS --processing-state VALID --exclude-expired --sort -uploadedDate --limit 1 --include preReleaseVersion --output json",
		"asc versions list --app 1000000001 --platform IOS --include build --paginate --output json",
	} {
		if !slices.Contains(all, want) {
			t.Errorf("did not run %q", want)
		}
	}
}

func TestVersionsThatCannotBeReadKeepTheLastReading(t *testing.T) {
	f, _ := withSources(t)
	first := snapshot(t, 0)
	// An answer of another shape must not read as no released version.
	f.write("asc_versions_list_1000000001.stdout", `{"versions":[]}`)
	second := snapshot(t, 1)

	equal(t, versionsOf(t, second, "Alpha", "App Store"), `["unread","asc output has no data",true,`+nightly91+`,null]`+"\n")
	was, now := listingOf(t, first, "Alpha", "App Store").Versions, listingOf(t, second, "Alpha", "App Store").Versions
	equal(t, now.ReadAt+"\n", was.ReadAt+"\n")
	equal(t, versionsOf(t, second, "Beta", "App Store"), `["read","",false,`+nightly91+`,null]`+"\n")
}

func TestSavePrintsTheVersions(t *testing.T) {
	withSources(t)
	out := runStores(t, 0, "--save")
	for _, want := range []string{
		"versions[6]{app,store,state,nightly,production,why}:\n",
		`  Alpha,App Store,read,1.0.0 (91),"",""` + "\n",
		`  Alpha,Google Play,pending,"","",`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func TestOnlyFailedVersionsAreRetried(t *testing.T) {
	f, w := withSources(t)
	now := time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC)
	k := clockKeeper(t, &now)
	fullRead(t, k)

	now = now.Add(24 * time.Hour)
	f.write("asc_versions_list_1000000001.stderr", "Error: no network")
	failed := listingOf(t, fullRead(t, k), "Alpha", "App Store").Versions
	equal(t, failed.State+" "+failed.RetryAt+"\n", "unread 2026-12-02T07:05:00Z\n")

	now = now.Add(5 * time.Minute)
	if err := os.Remove(filepath.Join(f.dir, "asc_versions_list_1000000001.stderr")); err != nil {
		t.Fatal(err)
	}
	s, made := retried(t, k, f, w)
	equal(t, made, "asc builds list --app 1000000001 --platform IOS --processing-state VALID --exclude-expired\n"+
		"asc versions list --app 1000000001 --platform IOS --include build --paginate --output json\n")
	equal(t, versionsOf(t, s, "Alpha", "App Store"), `["read","",false,`+nightly91+`,null]`+"\n")
	equal(t, listingOf(t, s, "Alpha", "App Store").Versions.RetryAt+"\n", "\n")
}
