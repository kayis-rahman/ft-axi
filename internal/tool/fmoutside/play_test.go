// The intent under test, as asked for the Play reader: with the view-only Play
// key, the daily store read also saves each Play app's release lifecycle states
// and the reviews in the account's monthly Cloud Storage reports; it only reads
// and never posts a reply; a failed source reads unread with why; and the key
// stays in its file. As asked later, it also saves each Play app's nightly (the
// newest build sent to testers) and production (the version released to the
// public), keeping the last reading when the read fails.
//
// The release answer and the report list's refusal are captured from Google's
// APIs with this reader's key, with identifiers and versions replaced. The key
// could not list the bucket yet and no app had a review report: the list answer
// follows Cloud Storage's JSON API. The CSVs keep the columns, encoding, link
// form and empty fields of a report downloaded from the account, with every
// value in them replaced. Releases in other tracks and states are the captured
// one with its name, version codes and state changed to the values Google's
// published API schema names.
package fmoutside

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/kayis-rahman/ft-axi/internal/outside"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

const (
	tokenURL   = "https://oauth2.googleapis.com/token"
	publisher  = "https://androidpublisher.googleapis.com/androidpublisher/v3/applications/"
	objects    = "https://storage.googleapis.com/storage/v1/b/pubsite_rev_1/o"
	bucketName = "pubsite_rev_1"
)

func releasesURL(pkg, track string) string {
	return publisher + pkg + "/tracks/" + track + "/releases"
}

func reportsURL(pkg string) string {
	return objects + "?prefix=reviews%2Freviews_" + pkg + "_"
}

func reportURL(pkg, month string) string {
	return objects + "/reviews%2Freviews_" + pkg + "_" + month + ".csv?alt=media"
}

// utf16CSV is a report as Google writes it: little-endian UTF-16 with a mark.
func utf16CSV(text string) string {
	raw := []byte{0xff, 0xfe}
	for _, unit := range utf16.Encode([]rune(text)) {
		raw = binary.LittleEndian.AppendUint16(raw, unit)
	}
	return string(raw)
}

// withPlay gives the stores a Play key file and Google's answers: nothing on
// any track and no report, until a test says otherwise.
func withPlay(t *testing.T) (fixture, *web, string) {
	t.Helper()
	f, w := withSources(t)
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	secret := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	raw, err := json.Marshal(map[string]string{"type": "service_account", "client_email": "reader@example.iam.gserviceaccount.com", "private_key": secret, "token_uri": tokenURL})
	if err != nil {
		t.Fatal(err)
	}
	f.write("key.json", string(raw))
	s := settingstest.Example()
	s.Stores.PlayKeyFile, s.Stores.PlayReportsBucket = filepath.Join(f.dir, "key.json"), bucketName
	settingstest.Write(t, f.dir, s)
	w.body[tokenURL] = `{"access_token":"stand-in-token","expires_in":3599,"token_type":"Bearer"}`
	for _, pkg := range []string{"com.example.alpha", "com.example.beta", "com.example.gamma"} {
		for _, track := range []string{"production", "beta", "alpha", "internal"} {
			w.status[releasesURL(pkg, track)] = http.StatusNoContent
		}
		w.body[reportsURL(pkg)] = captured(t, "play-reports-none.json")
		w.body[installsURL(pkg)] = captured(t, "play-reports-none.json")
		w.body[visitorsURL(pkg)] = captured(t, "play-reports-none.json")
	}
	return f, w, secret
}

func releases(t *testing.T, w *web, pkg, track string) {
	t.Helper()
	w.status[releasesURL(pkg, track)] = http.StatusOK
	w.body[releasesURL(pkg, track)] = captured(t, "play-releases.json")
}

// release is the captured release under another name, version codes and state.
type release struct {
	name  string
	codes []int
	state string
}

func trackAnswer(t *testing.T, w *web, pkg, track string, all ...release) {
	t.Helper()
	var answer map[string][]json.RawMessage
	if err := json.Unmarshal([]byte(captured(t, "play-releases.json")), &answer); err != nil {
		t.Fatal(err)
	}
	var list []any
	for _, r := range all {
		var one map[string]any
		if err := json.Unmarshal(answer["releases"][0], &one); err != nil {
			t.Fatal(err)
		}
		var artifacts []any
		for _, code := range r.codes {
			artifacts = append(artifacts, map[string]any{"versionCode": code})
		}
		one["releaseName"], one["activeArtifacts"], one["track"] = r.name, artifacts, track
		one["releaseLifecycleState"] = "RELEASE_LIFECYCLE_STATE_" + r.state
		list = append(list, one)
	}
	raw, err := json.Marshal(map[string]any{"releases": list})
	if err != nil {
		t.Fatal(err)
	}
	w.status[releasesURL(pkg, track)] = http.StatusOK
	w.body[releasesURL(pkg, track)] = string(raw)
}

func TestSaveKeepsEachPlayAppsNightlyAndProduction(t *testing.T) {
	_, w, _ := withPlay(t)
	const alpha = "com.example.alpha"
	// A staged release beside the one it replaces, and a newer one not yet out.
	trackAnswer(t, w, alpha, "production", release{"1.0.1", []int{9}, "PUBLISHED"},
		release{"1.0.0", []int{8}, "PUBLISHED"}, release{"1.3", []int{20}, "IN_REVIEW"})
	// The newest build testers have is on open testing, in two artifacts.
	trackAnswer(t, w, alpha, "beta", release{"1.2", []int{12, 13}, "PUBLISHED"})
	trackAnswer(t, w, alpha, "alpha", release{"1.1", []int{11}, "PUBLISHED"})
	trackAnswer(t, w, alpha, "internal", release{"1.0.2", []int{10}, "PUBLISHED"}, release{"1.4", []int{21}, "DRAFT"})
	// Beta has nothing out yet.
	trackAnswer(t, w, "com.example.beta", "internal", release{"0.1", []int{1}, "IN_REVIEW"})
	s := snapshot(t, 0)

	equal(t, versionsOf(t, s, "Alpha", "Google Play"), `["read","",false,{"version":"1.2","build":"13"},{"version":"1.0.1","build":"9"}]`+"\n")
	equal(t, versionsOf(t, s, "Beta", "Google Play"), `["read","",false,null,null]`+"\n")
}

func TestSaveReadsPlayReleaseStates(t *testing.T) {
	_, w, _ := withPlay(t)
	releases(t, w, "com.example.alpha", "alpha")
	s := snapshot(t, 0)
	equal(t, rows(sourceOf(t, s, "Alpha", "Google Play", "releases").Items),
		`["alpha/1.0.2/12/PUBLISHED","","",0,"alpha 1.0.2","PUBLISHED",""]`+"\n")
	// A published release leaves the public page's answer as it was.
	if got := listingOf(t, s, "Alpha", "Google Play").Status; got != "not public" {
		t.Errorf("status %q", got)
	}
	if got := rows(sourceOf(t, s, "Beta", "Google Play", "releases").Items); got != "" {
		t.Errorf("a track with no release gave %s", got)
	}

	review := edit(t, captured(t, "play-releases.json"), "RELEASE_LIFECYCLE_STATE_PUBLISHED", "RELEASE_LIFECYCLE_STATE_IN_REVIEW")
	w.body[releasesURL("com.example.alpha", "alpha")] = review
	s = snapshot(t, 0)
	if got := listingOf(t, s, "Alpha", "Google Play").Status; got != "not public, alpha IN_REVIEW" {
		t.Errorf("status %q", got)
	}
	if items := sourceOf(t, s, "Alpha", "Google Play", "releases").Items; len(items) != 1 || !items[0].New {
		t.Errorf("a changed state is not new: %+v", items)
	}
}

func TestSaveReadsPlayReviewsFromTheMonthlyReports(t *testing.T) {
	_, w, _ := withPlay(t)
	const pkg = "com.example.beta"
	w.body[reportsURL(pkg)] = captured(t, "play-reports.json")
	w.body[reportURL(pkg, "202611")] = utf16CSV(captured(t, "play-reviews-202611.csv"))
	w.body[reportURL(pkg, "202612")] = utf16CSV(captured(t, "play-reviews-202612.csv"))
	s := snapshot(t, 0)
	// Newest first; the review edited in December shows its newer words once.
	equal(t, rows(sourceOf(t, s, "Beta", "Google Play", "reviews").Items),
		`["review-b","2026-12-20T08:00:00Z","",2,"","It stops on level 3.\nWrite to [email removed]","a15"]`+"\n"+
			`["review-a","2026-12-02T10:00:00Z","",5,"Better now","The fix works, \"thank you\".","b0q"]`+"\n"+
			`["1793527200000 a15","2026-11-01T10:00:00Z","",4,"","","a15"]`+"\n")
}

func TestSavePlayOnlyReads(t *testing.T) {
	_, w, _ := withPlay(t)
	releases(t, w, "com.example.alpha", "production")
	w.body[reportsURL("com.example.beta")] = captured(t, "play-reports.json")
	for _, month := range []string{"202611", "202612"} {
		w.body[reportURL("com.example.beta", month)] = utf16CSV(captured(t, "play-reviews-"+month+".csv"))
	}
	snapshot(t, 0)
	var tokens, reads int
	for _, r := range w.requests {
		if !strings.HasSuffix(r.URL.Host, "googleapis.com") {
			continue
		}
		if r.URL.String() == tokenURL {
			tokens++
			continue
		}
		reads++
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer stand-in-token" {
			t.Errorf("%s %s is not an authorized read", r.Method, r.URL)
		}
	}
	// Three apps: four tracks and three report lists each, and two reports.
	if tokens != 1 || reads != 23 {
		t.Errorf("%d tokens and %d reads", tokens, reads)
	}
}

func TestSaveSaysWhyPlayIsUnread(t *testing.T) {
	f, w, secret := withPlay(t)
	releases(t, w, "com.example.alpha", "production")
	snapshot(t, 0)
	w.status[releasesURL("com.example.alpha", "production")] = http.StatusForbidden
	w.body[releasesURL("com.example.alpha", "production")] = `{"error":{"code":403,"message":"The caller does not have permission","status":"PERMISSION_DENIED"}}`
	s := snapshot(t, 1)
	src := sourceOf(t, s, "Alpha", "Google Play", "releases")
	if src.State != "unread" || src.Why != "the production track: Google answered HTTP 403: The caller does not have permission" || !src.Stale || len(src.Items) != 1 {
		t.Errorf("%+v", src)
	}
	if other := sourceOf(t, s, "Alpha", "Google Play", "reviews"); other.State != "read" {
		t.Errorf("the reviews: %+v", other)
	}

	// Google's message names the reader's address, which is not kept.
	w.status[reportsURL("com.example.alpha")] = http.StatusForbidden
	w.body[reportsURL("com.example.alpha")] = captured(t, "play-reports-refused.json")
	s = snapshot(t, 1)
	want := "the list of review reports: Google answered HTTP 403: [email removed] does not have storage.objects.list access"
	if got := sourceOf(t, s, "Alpha", "Google Play", "reviews"); got.State != "unread" || !strings.HasPrefix(got.Why, want) {
		t.Errorf("%+v", got)
	}

	// A file that is not a key is said so, without a word of what is in it.
	f.write("key.json", strings.Replace(secret, "PRIVATE KEY", "OTHER", 2))
	s = snapshot(t, 1)
	for _, name := range []string{"releases", "reviews"} {
		if got := sourceOf(t, s, "Alpha", "Google Play", name).Why; got != "the Play key file is not a service account key" {
			t.Errorf("%s: %q", name, got)
		}
	}
	lines := strings.Split(secret, "\n")
	saved, err := os.ReadFile(filepath.Join(f.dir, "Library", "Application Support", "fm-stores", "snapshot.json"))
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(lines[1:len(lines)-2], func(line string) bool { return strings.Contains(string(saved), line) }) {
		t.Error("the snapshot holds the key")
	}
}

// playState is Alpha's Google Play status, what it says is pending and each
// source's schedule.
func playState(t *testing.T, s outside.Snapshot) string {
	t.Helper()
	l := listingOf(t, s, "Alpha", "Google Play")
	out := fmt.Sprintf("%s | %s\n", l.Status, l.Pending)
	for _, src := range l.Sources {
		out += src.Source + " " + schedule(src)
	}
	return out
}

func TestOnlyTheFailedPlaySourceIsRetried(t *testing.T) {
	f, w, _ := withPlay(t)
	releases(t, w, "com.example.alpha", "alpha")
	releases(t, w, "com.example.alpha", "internal")
	inReview := edit(t, captured(t, "play-releases.json"), "RELEASE_LIFECYCLE_STATE_PUBLISHED", "RELEASE_LIFECYCLE_STATE_IN_REVIEW")
	w.body[releasesURL("com.example.alpha", "alpha")] = inReview
	now := time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC)
	k := clockKeeper(t, &now)
	first := fullRead(t, k)

	now = now.Add(24 * time.Hour)
	w.status[releasesURL("com.example.alpha", "alpha")] = http.StatusInternalServerError
	failed := fullRead(t, k)
	// The last answer holds while the releases cannot be read.
	equal(t, playState(t, failed), "not public, alpha IN_REVIEW | alpha IN_REVIEW\n"+
		`releases unread stale true, retry at "2026-12-02T07:05:00Z" after 0`+"\n"+
		`reviews read stale false, retry at "" after 0`+"\n")
	equal(t, rows(sourceOf(t, failed, "Alpha", "Google Play", "releases").Items), rows(sourceOf(t, first, "Alpha", "Google Play", "releases").Items))
	// The versions come from the same answers, so they fail and recover with them.
	const nightly = `{"version":"1.0.2","build":"12"}`
	equal(t, versionsOf(t, failed, "Alpha", "Google Play"), `["unread","the alpha track: Google answered HTTP 500",true,`+nightly+`,null]`+"\n")
	was, kept := listingOf(t, first, "Alpha", "Google Play").Versions, listingOf(t, failed, "Alpha", "Google Play").Versions
	equal(t, kept.ReadAt+" "+kept.RetryAt+"\n", was.ReadAt+" 2026-12-02T07:05:00Z\n")

	now = now.Add(5 * time.Minute)
	w.status[releasesURL("com.example.alpha", "alpha")] = http.StatusOK
	w.body[releasesURL("com.example.alpha", "alpha")] = captured(t, "play-releases.json")
	s, made := retried(t, k, f, w)
	equal(t, made, strings.Join([]string{
		releasesURL("com.example.alpha", "alpha"), releasesURL("com.example.alpha", "beta"),
		releasesURL("com.example.alpha", "internal"), releasesURL("com.example.alpha", "production"), tokenURL}, "\n")+"\n")
	equal(t, versionsOf(t, s, "Alpha", "Google Play"), `["read","",false,{"version":"1.0.2","build":"12"},null]`+"\n")
	but := []string{"Alpha releases", "Alpha Google Play versions"}
	before := strings.Replace(untouched(t, failed, but...), `,"pending":"alpha IN_REVIEW"`, "", 1)
	equal(t, untouched(t, s, but...), strings.Replace(before,
		`"status":"not public, alpha IN_REVIEW"`, `"status":"not public"`, 1))
	equal(t, playState(t, s), "not public | \n"+
		`releases read stale false, retry at "" after 0`+"\n"+
		`reviews read stale false, retry at "" after 0`+"\n")
}

// A Play listing that is not public still has sources, unlike a page that is
// read for them, so a retry of its status must leave them.
func TestARetriedPlayStatusKeepsTheSources(t *testing.T) {
	f, w, _ := withPlay(t)
	releases(t, w, "com.example.alpha", "alpha")
	w.body[releasesURL("com.example.alpha", "alpha")] = edit(t, captured(t, "play-releases.json"), "RELEASE_LIFECYCLE_STATE_PUBLISHED", "RELEASE_LIFECYCLE_STATE_IN_REVIEW")
	now := time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC)
	k := clockKeeper(t, &now)
	fullRead(t, k)

	now = now.Add(24 * time.Hour)
	w.status[playAlpha] = http.StatusInternalServerError
	fullRead(t, k)

	now = now.Add(5 * time.Minute)
	w.status[playAlpha] = http.StatusNotFound
	s, made := retried(t, k, f, w)
	equal(t, made, playAlpha+"\n")
	equal(t, playState(t, s), "not public, alpha IN_REVIEW | alpha IN_REVIEW\n"+
		`releases read stale false, retry at "" after 0`+"\n"+
		`reviews read stale false, retry at "" after 0`+"\n")
	equal(t, listingOf(t, s, "Alpha", "Google Play").Detail+"\n", "public page and Play key\n")
}
