// The intent under test, from the approved plan: create, start, stop, delete
// and status for one codespace of one repository, with 2 cores, a 240 minute
// idle timeout and 30 days of retention, created only with a $0 budget seen;
// delete refuses when the codespace holds unpushed work; status shows
// core-hours. The usage and machine answers are GitHub's own readings; the
// codespace answers follow GitHub's documented response.
package ftcodespace

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/codespace"
	"github.com/kayis-rahman/ft-axi/internal/invocation"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

const machines = `{"total_count":2,"machines":[
{"name":"basicLinux32gb","display_name":"2 cores, 8 GB RAM, 32 GB storage","cpus":2},
{"name":"standardLinux32gb","display_name":"4 cores, 16 GB RAM, 32 GB storage","cpus":4}]}`

const usage = `{"user":"someone","usageItems":[
{"product":"Actions","sku":"actions_linux","grossQuantity":2397,"netAmount":0,"unitType":"minutes"},
{"product":"Codespaces","sku":"codespaces_compute_d2","grossQuantity":0.98076,"netAmount":0,"unitType":"hours"},
{"product":"Codespaces","sku":"codespaces_compute_d4","grossQuantity":0.5,"netAmount":0,"unitType":"hours"},
{"product":"Codespaces","sku":"codespaces_storage","grossQuantity":0.016893841,"netAmount":0,"unitType":"gigabyte-months"}]}`

// space is one codespace of the example repository.
func space(state, git string) string {
	return fmt.Sprintf(`{"name":"fuzzy-space","state":%q,"repository":{"full_name":"example/alpha"},"machine":{"cpus":2},
"idle_timeout_minutes":240,"retention_period_minutes":43200,"git_status":%s}`, state, git)
}

const clean = `{"ref":"main","ahead":0,"behind":3,"has_unpushed_changes":false,"has_uncommitted_changes":false}`

// github stands in for gh-axi. It answers each request with the next of its
// answers, the last one again after that, and keeps the changing requests.
type github struct {
	answers map[string][]string
	changes []string
	// fail is an error line gh-axi would print for that request, instead of an answer.
	fail map[string]string
}

func (g *github) run(_ context.Context, name string, args ...string) ([]byte, error) {
	if name != "gh-axi" || args[0] != "api" {
		return nil, fmt.Errorf("unexpected %s %v", name, args)
	}
	method, path := args[1], args[2]
	if msg, ok := g.fail[method+" "+path]; ok {
		return []byte("error: " + msg + "\n"), errors.New("exit status 1")
	}
	wanted := slices.Index(args, "--jq")
	if method != "GET" {
		fields := args[3:]
		if wanted >= 0 {
			fields = args[3:wanted]
		}
		g.changes = append(g.changes, strings.TrimSpace(method+" "+path+" "+strings.Join(fields, " ")))
		if wanted < 0 {
			return nil, nil
		}
	}
	queue := g.answers[method+" "+path]
	if len(queue) == 0 {
		return []byte("error: Insufficient permissions for this action\ncode: FORBIDDEN\n"), errors.New("exit status 1")
	}
	if len(queue) > 1 {
		g.answers[method+" "+path] = queue[1:]
	}
	return []byte(base64.StdEncoding.EncodeToString([]byte(queue[0])) + "\n"), nil
}

const (
	list  = "GET /user/codespaces?per_page=100"
	look  = "GET /user/codespaces/fuzzy-space"
	spent = "GET /users/someone/settings/billing/usage/summary?year=2026&month=12"
	make_ = "POST /repos/example/alpha/codespaces"
)

func account(spaces ...string) *github {
	return &github{answers: map[string][]string{
		list:        {`{"codespaces":[` + strings.Join(spaces, ",") + `]}`},
		"GET /user": {`{"login":"someone"}`},
		spent:       {usage},
		"GET /repos/example/alpha/codespaces/machines": {machines},
	}}
}

// run runs a command line against g with the example settings, or with cfg as
// their codespace section.
func run(t *testing.T, g *github, cfg *settings.Codespace, wantCode int, args ...string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	s := settingstest.Example()
	if cfg != nil {
		s.Codespace = cfg
	}
	settingstest.Write(t, home, s)
	invocation.Set(false, []string{"codespace"})
	t.Cleanup(func() { invocation.Set(false, nil) })
	c := &codespace.Client{
		Run:   g.run,
		Now:   func() time.Time { return time.Date(2026, 12, 28, 21, 0, 0, 0, time.UTC) },
		Pause: func(context.Context) error { return nil },
	}
	var out strings.Builder
	if code := command(context.Background(), c, args, &out); code != wantCode {
		t.Fatalf("%v exited %d, want %d; printed: %s", args, code, wantCode, out.String())
	}
	return out.String()
}

func says(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(out, p) {
			t.Errorf("no %q in:\n%s", p, out)
		}
	}
}

func changed(t *testing.T, g *github, want ...string) {
	t.Helper()
	if !slices.Equal(g.changes, want) {
		t.Errorf("changes sent: %q, want %q", g.changes, want)
	}
}

func TestStatusShowsTheRepositorysCodespaceAndCoreHours(t *testing.T) {
	other := strings.ReplaceAll(strings.ReplaceAll(space("Available", clean), "example/alpha", "example/beta"), "fuzzy", "other")
	g := account(space("Shutdown", clean), other)
	out := run(t, g, nil, 0)
	// 0.98076 hours on 2 cores and 0.5 on 4.
	says(t, out, "fuzzy-space,Shutdown,2,240", "core_hours: 3.96", "storage_gb_months: 0.02", "billed_usd: 0", "2026-12")
	if strings.Contains(out, "other-space") {
		t.Errorf("another repository's codespace shown:\n%s", out)
	}
	changed(t, g)
}

func TestCreateMakesATwoCoreCodespaceAndWaitsForIt(t *testing.T) {
	g := account()
	g.answers[make_] = []string{space("Queued", "null")}
	g.answers[look] = []string{space("Provisioning", "null"), space("Available", clean)}
	says(t, run(t, g, nil, 0, "create"), "created: fuzzy-space", "fuzzy-space,Available")
	changed(t, g, make_+" --raw-field machine=basicLinux32gb --field idle_timeout_minutes=240 --field retention_period_minutes=43200")
}

func TestCreateFailsWhenGitHubShortensTheIdleTimeout(t *testing.T) {
	g := account()
	g.answers[make_] = []string{strings.Replace(space("Available", clean), "240", "30", 1)}
	says(t, run(t, g, nil, 1, "create"), "fuzzy-space,Available,2,30", "did not give it a 240 minute idle timeout")
}

func TestCreateNeedsAZeroBudget(t *testing.T) {
	g := account()
	says(t, run(t, g, &settings.Codespace{Repo: "example/alpha"}, 1, "create"), "budget_checked")
	changed(t, g)

	g = account()
	g.answers[spent] = []string{strings.Replace(usage, `"grossQuantity":0.5,"netAmount":0`, `"grossQuantity":0.5,"netAmount":0.18`, 1)}
	says(t, run(t, g, nil, 1, "create"), "0.18 USD", "nothing was created")
	changed(t, g)

	g = account()
	delete(g.answers, spent)
	says(t, run(t, g, nil, 1, "create"), "nothing was created")
	changed(t, g)
}

func TestCreateKeepsTheOneThatIsThere(t *testing.T) {
	g := account(space("Shutdown", clean))
	says(t, run(t, g, nil, 0, "create"), "already there")
	changed(t, g)
}

func TestStartAndStopWaitForTheNewState(t *testing.T) {
	g := account(space("Shutdown", clean))
	g.answers[look] = []string{space("Starting", clean), space("Available", clean)}
	says(t, run(t, g, nil, 0, "start"), "fuzzy-space,Available")
	changed(t, g, "POST /user/codespaces/fuzzy-space/start")

	g = account(space("Available", clean))
	g.answers[look] = []string{space("ShuttingDown", clean), space("Shutdown", clean)}
	says(t, run(t, g, nil, 0, "stop"), "fuzzy-space,Shutdown")
	changed(t, g, "POST /user/codespaces/fuzzy-space/stop")

	g = account(space("Shutdown", clean))
	says(t, run(t, g, nil, 0, "stop"), "already stopped")
	changed(t, g)
}

func TestStartRefusesWithTwoCodespaces(t *testing.T) {
	g := account(space("Shutdown", clean), strings.Replace(space("Shutdown", clean), "fuzzy", "spare", 1))
	says(t, run(t, g, nil, 1, "start"), "fuzzy-space, spare-space")
	changed(t, g)
}

func TestDeleteRemovesACleanCodespace(t *testing.T) {
	g := account(space("Shutdown", clean))
	says(t, run(t, g, nil, 0, "delete", "fuzzy-space"), "deleted: fuzzy-space")
	changed(t, g, "DELETE /user/codespaces/fuzzy-space")
}

func TestDeleteRefusesWhatMayHoldWork(t *testing.T) {
	for name, git := range map[string]string{
		"uncommitted": strings.Replace(clean, `"has_uncommitted_changes":false`, `"has_uncommitted_changes":true`, 1),
		"unpushed":    strings.Replace(clean, `"has_unpushed_changes":false`, `"has_unpushed_changes":true`, 1),
		"ahead":       strings.Replace(clean, `"ahead":0`, `"ahead":2`, 1),
		"no status":   "null",
		"half status": `{"ref":"main"}`,
	} {
		g := account(space("Shutdown", git))
		if out := run(t, g, nil, 1, "delete", "fuzzy-space"); !strings.Contains(out, "not deleted") {
			t.Errorf("%s: %s", name, out)
		}
		changed(t, g)
	}
}

func TestDeleteOfAnotherNameDeletesNothing(t *testing.T) {
	g := account(space("Shutdown", clean))
	says(t, run(t, g, nil, 0, "delete", "other"), "no codespace named other")
	changed(t, g)
}

func TestARefusedSignInNamesTheScope(t *testing.T) {
	g := account()
	delete(g.answers, list)
	says(t, run(t, g, nil, 1, "status"), "Insufficient permissions", "codespace scope")
}

// Intent: a billing usage summary that answers HTTP 404 is how a sign-in
// without the user scope shows up. Name that scope, and the command that adds
// it. Another failure, or a 404 from another request, must not blame it.
func TestABillingSummary404NamesTheUserScope(t *testing.T) {
	const fix = "gh auth refresh -h github.com -s user"
	g := account()
	g.fail = map[string]string{spent: "gh: Not Found (HTTP 404)"}
	says(t, run(t, g, nil, 1), "HTTP 404", "user scope", fix)
	says(t, run(t, g, nil, 1, "create"), "nothing was created", "user scope", fix)

	g = account()
	g.fail = map[string]string{spent: "gh: HTTP 502"}
	out := run(t, g, nil, 1)
	says(t, out, "HTTP 502")
	if strings.Contains(out, "user scope") {
		t.Errorf("blamed the user scope for a 502:\n%s", out)
	}

	g = account()
	g.fail = map[string]string{list: "gh: Not Found (HTTP 404)"}
	out = run(t, g, nil, 1)
	says(t, out, "HTTP 404")
	if strings.Contains(out, "user scope") {
		t.Errorf("blamed the user scope for a list 404:\n%s", out)
	}
}
