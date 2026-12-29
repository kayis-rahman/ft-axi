// The intent under test, as asked for the daily store read: save one snapshot
// with history that a panel reads, holding each listing's status, App Store
// reviews, TestFlight feedback and crashes, App Review messages, itch.io
// comments and TapTap reviews. A failed source reads unread with why; an ended
// Apple session keeps the last messages, marked stale, and nothing signs in;
// an item is new in the first read that shows it; the files are mode 600 and no
// tester email is kept; a rejection that waits on Apple does not read like one
// that owes a reply. As asked later, a source that fails keeps its last known
// status.
//
// The App Store answers are captured from asc 7.19.2 and the pages from
// itch.io and taptap.io, with identifiers, people and their words replaced. No
// app had a review, feedback or crash to capture: those entries are built from
// the field names in Apple's published API specification.
package fmoutside

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kayis-rahman/ft-axi/internal/outside"
)

const (
	tapReviewsGamma = tapGamma + "/review"

	feedbackEntry = `{"type":"betaFeedbackScreenshotSubmissions","id":"feedback-1","attributes":{"createdDate":"2026-12-26T10:00:00Z","comment":"The map button is small. Write to pat.tester@example.org","email":"pat.tester@example.org","deviceModel":"iPhone15_3","osVersion":"26.2","screenshots":[{"url":"https://example.com/1.png"}]}}`
	crashEntry    = `{"type":"betaFeedbackCrashSubmissions","id":"crash-1","attributes":{"createdDate":"2026-12-26T11:00:00Z","comment":"It closed","email":"pat.tester@example.org","deviceModel":"iPad14_1","osVersion":"26.1"}}`
	reviewEntry   = `{"type":"customerReviews","id":"review-1","attributes":{"rating":4,"title":"Nice","body":"My child likes the bridge level.","reviewerNickname":"Sam","createdDate":"2026-12-25T09:00:00-08:00","territory":"USA"}}`
)

// entry adds one entry to a captured empty list.
func entry(t *testing.T, file, entry string) string {
	t.Helper()
	return edit(t, captured(t, file), `"data": []`, `"data": [`+entry+`]`)
}

// owed is a captured thread as it stood before the developer answered it.
func owed(t *testing.T) string {
	t.Helper()
	var show map[string]any
	if err := json.Unmarshal([]byte(captured(t, "asc-web-review-show.json")), &show); err != nil {
		t.Fatal(err)
	}
	thread := show["threads"].([]any)[0].(map[string]any)
	thread["messages"] = slices.DeleteFunc(thread["messages"].([]any), func(m any) bool {
		return m.(map[string]any)["fromActor"].(map[string]any)["actorType"] == "USER"
	})
	raw, err := json.Marshal(show)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// withSources adds every source's captured answer to the stores' stand-ins.
func withSources(t *testing.T) (fixture, *web) {
	t.Helper()
	f, w := withStores(t)
	f.write("asc_web_auth_status.stdout", captured(t, "asc-web-auth-live.json"))
	f.write("asc_web_review_show.stdout", captured(t, "asc-web-review-show.json"))
	f.write("asc_web_review_show_1000000003.stdout", owed(t))
	f.write("asc_reviews_list.stdout", captured(t, "asc-reviews.json"))
	f.write("asc_testflight_feedback_list.stdout", captured(t, "asc-testflight-feedback.json"))
	f.write("asc_testflight_crashes_list.stdout", captured(t, "asc-testflight-crashes.json"))
	f.write("asc_builds_list.stdout", captured(t, "asc-builds-nightly.json"))
	f.write("asc_versions_list.stdout", captured(t, "asc-versions.json"))
	f.write("asc_testflight_groups_list.stdout", captured(t, "asc-testflight-groups.json"))
	f.write("asc_testflight_testers_list.stdout", captured(t, "asc-testflight-testers.json"))
	w.status[tapGamma], w.status[tapReviewsGamma] = 200, 200
	w.body[itchBeta] = captured(t, "itch-comments.html")
	w.body[tapReviewsGamma] = captured(t, "taptap-reviews.html")
	return f, w
}

func snapshot(t *testing.T, wantCode int) outside.Snapshot {
	t.Helper()
	var s outside.Snapshot
	out := runStores(t, wantCode, "--save", "--json")
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return s
}

func listingOf(t *testing.T, s outside.Snapshot, app, store string) outside.Listing {
	t.Helper()
	for _, l := range s.Stores {
		if l.App == app && l.Store == store {
			return l
		}
	}
	t.Fatalf("no %s %s in the snapshot", app, store)
	return outside.Listing{}
}

func sourceOf(t *testing.T, s outside.Snapshot, app, store, name string) outside.Source {
	t.Helper()
	for _, src := range listingOf(t, s, app, store).Sources {
		if src.Source == name {
			return src
		}
	}
	t.Fatalf("no %s source for %s %s", name, app, store)
	return outside.Source{}
}

// rows is one line for each item, without the times of this read.
func rows(items []outside.Item) string {
	var b strings.Builder
	for _, it := range items {
		raw, _ := json.Marshal([]any{it.ID, it.Date, it.Author, it.Rating, it.Title, it.Text, it.Device})
		b.Write(raw)
		b.WriteByte('\n')
	}
	return b.String()
}

func TestSaveKeepsEverySourceOfEveryListing(t *testing.T) {
	f, _ := withSources(t)
	f.write("asc_reviews_list_1000000001.stdout", entry(t, "asc-reviews.json", reviewEntry))
	f.write("asc_testflight_feedback_list_1000000001.stdout", entry(t, "asc-testflight-feedback.json", feedbackEntry))
	f.write("asc_testflight_crashes_list_1000000001.stdout", entry(t, "asc-testflight-crashes.json", crashEntry))
	s := snapshot(t, 0)

	var have []string
	for _, l := range s.Stores {
		for _, src := range l.Sources {
			have = append(have, l.App+" | "+l.Store+" | "+src.Source+" | "+src.State)
		}
	}
	var want []string
	for _, app := range []string{"Alpha", "Beta", "Gamma"} {
		for _, name := range []string{"reviews", "testflight feedback", "testflight crashes", "app review"} {
			want = append(want, app+" | App Store | "+name+" | read")
		}
		switch app {
		case "Beta":
			want = append(want, "Beta | itch.io | comments | read")
		case "Gamma":
			want = append(want, "Gamma | TapTap | reviews | read")
		}
	}
	equal(t, strings.Join(have, "\n")+"\n", strings.Join(want, "\n")+"\n")

	equal(t, rows(sourceOf(t, s, "Alpha", "App Store", "reviews").Items),
		`["review-1","2026-12-25T09:00:00-08:00","Sam",4,"Nice","My child likes the bridge level.",""]`+"\n")
	equal(t, rows(sourceOf(t, s, "Alpha", "App Store", "testflight feedback").Items),
		`["feedback-1","2026-12-26T10:00:00Z","",0,"1 screenshot","The map button is small. Write to [email removed]","iPhone15_3 26.2"]`+"\n")
	equal(t, rows(sourceOf(t, s, "Alpha", "App Store", "testflight crashes").Items),
		`["crash-1","2026-12-26T11:00:00Z","",0,"","It closed","iPad14_1 26.1"]`+"\n")
	equal(t, rows(sourceOf(t, s, "Alpha", "App Store", "app review").Items),
		`["message-1","2026-12-24T15:48:00.862Z","you",0,"","Thank you. Our answers follow.",""]`+"\n"+
			`["message-2","2026-12-23T02:05:19.344Z","you",0,"","Thank you. Our answers follow.",""]`+"\n"+
			`["message-3","2026-12-23T01:54:14.526Z","Apple",0,"2.1 Performance: App Completeness","Additional information is required for review of this submission to proceed.",""]`+"\n")
	equal(t, rows(sourceOf(t, s, "Beta", "itch.io", "comments").Items[:1]),
		`["18397868","2026-12-26T09:19:32Z","Player 1",0,"","Comment 1, it's fun.\nSecond line.",""]`+"\n")
	if got := len(sourceOf(t, s, "Beta", "itch.io", "comments").Items); got != 4 {
		t.Errorf("%d comments, want the 4 on the page", got)
	}
	equal(t, rows(sourceOf(t, s, "Gamma", "TapTap", "reviews").Items),
		`["https://www.taptap.io/post/1","2026-12-06T12:44:01.000Z","Player 1",5,"","Review 1\nSecond line.",""]`+"\n"+
			`["https://www.taptap.io/post/2","2026-11-28T19:59:57.000Z","Player 2",5,"","Review 2\nSecond line.",""]`+"\n")

	// No tester address anywhere in what was saved.
	err := filepath.WalkDir(filepath.Join(f.dir, "Library"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("%s is mode %o", path, mode)
		}
		raw, err := os.ReadFile(path)
		if strings.Contains(string(raw), "pat.tester") {
			t.Errorf("%s holds a tester's address", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.dir, "Library", "Application Support", "fm-stores")
	history, err := filepath.Glob(filepath.Join(dir, "history", "*.json"))
	if err != nil || len(history) != 1 {
		t.Fatalf("history %v, %v", history, err)
	}
	latest, err := os.ReadFile(filepath.Join(dir, "snapshot.json"))
	if err != nil {
		t.Fatal(err)
	}
	kept, err := os.ReadFile(history[0])
	if err != nil {
		t.Fatal(err)
	}
	equal(t, string(kept), string(latest))
}

func TestARejectionWaitingOnAppleDoesNotReadLikeAReplyOwed(t *testing.T) {
	withSources(t)
	s := snapshot(t, 0)
	equal(t, listingOf(t, s, "Alpha", "App Store").Status+"\n", "REJECTED, waiting on Apple\n")
	equal(t, listingOf(t, s, "Gamma", "App Store").Status+"\n", "REJECTED, reply owed\n")
}

func TestAnItemIsNewOnlyInTheFirstReadThatShowsIt(t *testing.T) {
	_, w := withSources(t)
	all := captured(t, "itch-comments.html")
	// The page before its newest comment arrived.
	from, to := strings.Index(all, `<div id="post-18397868"`), strings.Index(all, `<div id="post-18113190"`)
	w.body[itchBeta] = all[:from] + all[to:]
	fresh := func(s outside.Snapshot) string {
		var ids []string
		for _, it := range sourceOf(t, s, "Beta", "itch.io", "comments").Items {
			if it.New {
				ids = append(ids, it.ID)
			}
		}
		return strings.Join(ids, " ") + "\n"
	}
	first := snapshot(t, 0)
	equal(t, fresh(first), "18113190 18098762 "+sourceOf(t, first, "Beta", "itch.io", "comments").Items[2].ID+"\n")
	w.body[itchBeta] = all
	second := snapshot(t, 0)
	equal(t, fresh(second), "18397868\n")
	equal(t, sourceOf(t, second, "Beta", "itch.io", "comments").Items[1].FirstSeen, sourceOf(t, first, "Beta", "itch.io", "comments").Items[0].FirstSeen)
	equal(t, fresh(snapshot(t, 0)), "\n")
}

func TestAnEndedAppleSessionKeepsTheLastMessagesAndSignsNothingIn(t *testing.T) {
	t.Setenv("ASC_WEB_NO_AUTO_LOGIN", "0")
	f, _ := withSources(t)
	first := snapshot(t, 0)
	if err := os.Remove(filepath.Join(f.dir, "calls")); err != nil {
		t.Fatal(err)
	}
	f.write("asc_web_auth_status.stdout", captured(t, "asc-web-auth-ended.json"))
	second := snapshot(t, 1)

	was, now := sourceOf(t, first, "Alpha", "App Store", "app review"), sourceOf(t, second, "Alpha", "App Store", "app review")
	equal(t, now.State+" "+now.Why+"\n", `unread the Apple web session has ended; the account's owner signs in again with "asc web auth login"`+"\n")
	if !now.Stale || now.ReadAt != was.ReadAt {
		t.Errorf("stale %v, read at %q, want the earlier read %q marked stale", now.Stale, now.ReadAt, was.ReadAt)
	}
	equal(t, rows(now.Items), rows(was.Items))
	// Whose turn it was is part of the last known status.
	equal(t, listingOf(t, second, "Alpha", "App Store").Status+"\n", "REJECTED, waiting on Apple\n")

	calls, err := os.ReadFile(filepath.Join(f.dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		if strings.HasPrefix(call, "asc web ") && call != "asc web auth status --output json" {
			t.Errorf("ran %q with no live session", call)
		}
	}
	signIn, err := os.ReadFile(filepath.Join(f.dir, "sign-in"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(signIn)), "\n") {
		equal(t, line+"\n", "ASC_WEB_NO_AUTO_LOGIN=1\n")
	}
}

// Every command the read runs is one that only reads.
func TestSaveRunsOnlyReadingCommands(t *testing.T) {
	f, w := withSources(t)
	snapshot(t, 0)
	calls, err := os.ReadFile(filepath.Join(f.dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	reading := []string{"asc review status ", "asc reviews list ", "asc testflight feedback list ", "asc testflight crashes list ", "asc testflight groups list ", "asc testflight testers list ", "asc web auth status ", "asc web review show ", "asc builds list ", "asc versions list "}
	for _, call := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
		if !slices.ContainsFunc(reading, func(p string) bool { return strings.HasPrefix(call, p) }) {
			t.Errorf("ran %q", call)
		}
	}
	for _, r := range w.requests {
		if r.Method != "GET" {
			t.Errorf("%s %s", r.Method, r.URL)
		}
	}
}

func TestAFailedSourceReadsUnreadAndKeepsWhatItShowed(t *testing.T) {
	_, w := withSources(t)
	first := snapshot(t, 0)
	// A page that lost its comments section must not read as no comments.
	w.body[itchBeta] = "<html><body>new layout</body></html>"
	w.status[tapReviewsGamma] = 500
	second := snapshot(t, 1)
	for _, c := range []struct{ app, store, name, why string }{
		{"Beta", "itch.io", "comments", "no comments section on the page: comments are off or the layout changed"},
		{"Gamma", "TapTap", "reviews", "the page answered HTTP 500"},
	} {
		was, now := sourceOf(t, first, c.app, c.store, c.name), sourceOf(t, second, c.app, c.store, c.name)
		equal(t, now.State+": "+now.Why+"\n", "unread: "+c.why+"\n")
		if !now.Stale || now.ReadAt != was.ReadAt {
			t.Errorf("%s: stale %v, read at %q", c.name, now.Stale, now.ReadAt)
		}
		equal(t, rows(now.Items), rows(was.Items))
	}
}

func TestPagesWithNothingPostedReadAsNone(t *testing.T) {
	_, w := withSources(t)
	w.body[itchBeta] = captured(t, "itch-no-comments.html")
	w.body[tapReviewsGamma] = captured(t, "taptap-no-reviews.html")
	s := snapshot(t, 0)
	for _, src := range []outside.Source{
		sourceOf(t, s, "Beta", "itch.io", "comments"),
		sourceOf(t, s, "Gamma", "TapTap", "reviews"),
	} {
		if src.State != "read" || len(src.Items) != 0 {
			t.Errorf("%s: %s with %d items", src.Source, src.State, len(src.Items))
		}
	}
}
