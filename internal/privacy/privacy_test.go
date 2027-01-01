// The intent of every test here is the owner's ask for this job: one site pull
// request when an app's privacy text differs from the site's, no second one,
// never a merge, and a live check after the merge whose failure is told.
package privacy

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/testlab"
)

const (
	oldBlob = "1111111111111111111111111111111111111111"
	newBlob = "2222222222222222222222222222222222222222"
)

// world stands in for GitHub and for this computer's tools.
type world struct {
	t *testing.T
	// app is the blob of the app's text on its main; sites is the blob the
	// site's sources file records, by ref.
	app   string
	sites map[string]string
	// prs and branches are keyed by branch name.
	prs      map[string]map[string]any
	branches map[string]string

	writes  []string
	synced  int
	checked []string
	liveErr error
	notes   []string
}

func (w *world) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	answer := func(code int, v any) {
		out.WriteHeader(code)
		_ = json.NewEncoder(out).Encode(v)
	}
	file := func(sha, content string) {
		answer(200, map[string]string{"sha": sha, "content": base64.StdEncoding.EncodeToString([]byte(content))})
	}
	if r.Method != "GET" {
		w.writes = append(w.writes, r.Method+" "+r.URL.Path)
	}
	switch path := r.URL.Path; {
	case path == "/repos/me/site/contents/src/sources.json":
		// Every app is made up alike: one text, recorded the same.
		entry := map[string]string{"commit": "c1", "blob": w.sites[r.URL.Query().Get("ref")]}
		b, _ := json.Marshal(map[string]any{"game": entry, "other": entry})
		file("x", string(b))
	case strings.HasSuffix(path, "/contents/store/privacy.json"):
		file("x", `{"page":{"text":"docs/privacy.md"}}`)
	case strings.HasSuffix(path, "/contents/docs/privacy.md"):
		file(w.app, "text")
	case path == "/repos/me/site/pulls" && r.Method == "GET":
		if pr := w.prs[strings.TrimPrefix(r.URL.Query().Get("head"), "me:")]; pr != nil {
			answer(200, []any{pr})
			return
		}
		answer(200, []any{})
	case path == "/repos/me/site/pulls" && r.Method == "POST":
		var body struct{ Head string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		number := 7 + len(w.prs)
		w.prs[body.Head] = map[string]any{"number": number, "html_url": fmt.Sprintf("https://example.com/pull/%d", number),
			"state": "open", "head": map[string]string{"sha": w.branches[body.Head]}}
		answer(201, w.prs[body.Head])
	case strings.HasPrefix(path, "/repos/me/site/git/ref/heads/"):
		head := w.branches[strings.TrimPrefix(path, "/repos/me/site/git/ref/heads/")]
		if head == "" {
			answer(404, nil)
			return
		}
		answer(200, map[string]any{"object": map[string]string{"sha": head}})
	default:
		w.t.Errorf("unexpected %s %s", r.Method, r.URL)
		answer(500, nil)
	}
}

func (w *world) Sync(_ context.Context, app settings.PrivacyApp, _, lease string) (string, error) {
	branch := Branch(app.Page)
	if lease != w.branches[branch] {
		return "", errors.New("the branch moved")
	}
	w.synced++
	head := fmt.Sprintf("head%d", w.synced)
	w.branches[branch], w.sites[head] = head, w.app
	if pr := w.prs[branch]; pr != nil {
		pr["head"] = map[string]string{"sha": head}
	}
	return head, nil
}

func (w *world) Live(_ context.Context, _ settings.PrivacyApp, commit string) error {
	w.checked = append(w.checked, commit)
	return w.liveErr
}

func newWorld(t *testing.T, app string) (*world, *Timer) {
	w := &world{t: t, app: app, sites: map[string]string{"main": oldBlob},
		prs: map[string]map[string]any{}, branches: map[string]string{}}
	s := httptest.NewServer(w)
	t.Cleanup(s.Close)
	return w, &Timer{
		Config: &settings.Privacy{
			GitHubOwner: "me",
			Site:        settings.PrivacySite{Repo: "site", Sources: "src/sources.json"},
			Apps:        []settings.PrivacyApp{{Name: "Game", Page: "game", Repo: "game"}},
		},
		GitHub: &testlab.Client{BaseURL: s.URL, HTTP: s.Client(), Token: func(context.Context) (string, error) { return "token", nil }},
		Tools:  w,
		Dir:    t.TempDir(),
		Notify: func(m string) error { w.notes = append(w.notes, m); return nil },
		Log:    func(string) {},
	}
}

var start = time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)

func tick(t *testing.T, timer *Timer, after time.Duration) {
	t.Helper()
	if err := timer.Tick(context.Background(), start.Add(after), false); err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, what string, got, expected int) {
	t.Helper()
	if got != expected {
		t.Errorf("%s: %d, want %d", what, got, expected)
	}
}

func TestChangedTextOpensOnePullRequestAndNeverMerges(t *testing.T) {
	w, timer := newWorld(t, newBlob)
	for i := range 3 {
		tick(t, timer, time.Duration(i)*15*time.Minute)
	}
	want(t, "syncs", w.synced, 1)
	if got := strings.Join(w.writes, "; "); got != "POST /repos/me/site/pulls" {
		t.Errorf("writes: %s", got)
	}
	want(t, "notices", len(w.notes), 1)
	if len(w.notes) == 1 && !strings.Contains(w.notes[0], "https://example.com/pull/7") {
		t.Errorf("the notice names no pull request: %s", w.notes[0])
	}
}

func TestSameTextOpensNothing(t *testing.T) {
	w, timer := newWorld(t, oldBlob)
	tick(t, timer, 0)
	want(t, "syncs", w.synced, 0)
	want(t, "writes", len(w.writes), 0)
}

func TestTextChangedAgainUpdatesTheOpenPullRequest(t *testing.T) {
	w, timer := newWorld(t, newBlob)
	tick(t, timer, 0)
	w.app = "3333333333333333333333333333333333333333"
	tick(t, timer, 15*time.Minute)
	want(t, "syncs", w.synced, 2)
	want(t, "pull requests opened", len(w.writes), 1)
	want(t, "notices", len(w.notes), 1)
}

func TestAnotherPersonsCommitOnTheBranchIsNotOverwritten(t *testing.T) {
	w, timer := newWorld(t, newBlob)
	tick(t, timer, 0)
	w.branches["privacy-sync-game"] = "edited"
	w.app = "3333333333333333333333333333333333333333"
	tick(t, timer, 15*time.Minute)
	want(t, "syncs", w.synced, 1)
	want(t, "notices", len(w.notes), 2)
}

func TestClosedPullRequestIsNotOpenedAgainForTheSameText(t *testing.T) {
	w, timer := newWorld(t, newBlob)
	tick(t, timer, 0)
	w.prs["privacy-sync-game"]["state"] = "closed"
	tick(t, timer, 15*time.Minute)
	want(t, "syncs", w.synced, 1)
	want(t, "writes", len(w.writes), 1)

	w.app = "3333333333333333333333333333333333333333"
	tick(t, timer, 30*time.Minute)
	want(t, "syncs after a newer text", w.synced, 2)
	want(t, "writes after a newer text", len(w.writes), 2)
}

func TestDryRunWritesNothing(t *testing.T) {
	w, timer := newWorld(t, newBlob)
	if err := timer.Tick(context.Background(), start, true); err != nil {
		t.Fatal(err)
	}
	want(t, "writes", len(w.writes)+w.synced+len(w.notes)+len(w.checked), 0)
}

func TestLiveCheckAfterMerge(t *testing.T) {
	w, timer := newWorld(t, oldBlob)
	tick(t, timer, 0)
	tick(t, timer, 15*time.Minute)
	want(t, "checks of one published text", len(w.checked), 1)

	// A merge puts the new text on the site's main; the site has not released it.
	w.app, w.sites["main"] = newBlob, newBlob
	w.liveErr = errors.New("the page is behind")
	tick(t, timer, time.Hour)
	want(t, "notices while the release may still come", len(w.notes), 0)
	tick(t, timer, 2*time.Hour)
	tick(t, timer, 3*time.Hour)
	want(t, "notices once it did not", len(w.notes), 1)
	state, err := LoadState(timer.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := state.Apps["game"].Failed; got != "the page is behind" {
		t.Errorf("failure kept: %q", got)
	}

	w.liveErr = nil
	tick(t, timer, 4*time.Hour)
	tick(t, timer, 5*time.Hour)
	want(t, "checks", len(w.checked), 5)
	if state, _ = LoadState(timer.Dir); state.Apps["game"].Failed != "" || !state.Apps["game"].Passed {
		t.Errorf("state after a pass: %+v", state.Apps["game"])
	}
}

// One app's text can wait, its pull request closed or open, while another's is
// published.
func TestEachAppHasItsOwnPullRequest(t *testing.T) {
	w, timer := newWorld(t, newBlob)
	tick(t, timer, 0)
	w.prs["privacy-sync-game"]["state"] = "closed"
	timer.Config.Apps = append(timer.Config.Apps, settings.PrivacyApp{Name: "Other", Page: "other", Repo: "other"})
	tick(t, timer, 15*time.Minute)
	want(t, "syncs", w.synced, 2)
	if w.prs["privacy-sync-other"] == nil || w.prs["privacy-sync-game"]["state"] != "closed" {
		t.Errorf("pull requests: %v", w.prs)
	}
}
