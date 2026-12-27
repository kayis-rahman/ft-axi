package outside

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
)

// listLimit is one page of each App Store list, newest first, so anything new
// is in it.
const listLimit = "200"

// noDownload matches no attachment, so reading a thread saves no file.
const noDownload = "download-nothing"

// An open rejection waits on Apple once the newest message of each thread is
// the developer's. Apple's version state is "rejected" either way.
const (
	turnOwner = "reply owed"
	turnApple = "waiting on Apple"
)

// webSession is whether asc's cached Apple web session can be used, asked once
// a snapshot. Its mutex also keeps two commands off the one session cache.
type webSession struct {
	mu  sync.Mutex
	err error
}

func newWebSession(ctx context.Context) *webSession {
	return &webSession{err: WebSession(ctx)}
}

// ASC runs asc with its automatic sign-in off and returns what it printed.
func ASC(ctx context.Context, args ...string) ([]byte, error) {
	return run(ctx, "asc", args...)
}

// WebSession says why asc's cached Apple web session cannot be used, and nil
// when it can. It asks with "asc web auth status", which signs nothing in.
func WebSession(ctx context.Context) error {
	raw, err := ASC(ctx, "web", "auth", "status", "--output", "json")
	if err != nil {
		return fmt.Errorf("cannot tell whether the Apple web session is live: %w", err)
	}
	var status struct {
		Authenticated *bool `json:"authenticated"`
	}
	switch err := json.Unmarshal(raw, &status); {
	case err != nil || status.Authenticated == nil:
		return errors.New("cannot tell whether the Apple web session is live: unexpected asc output")
	case !*status.Authenticated:
		return errors.New(`the Apple web session has ended; the account's owner signs in again with "asc web auth login"`)
	}
	return nil
}

// appStoreSources reads the sources want picks. It also says whose turn an open
// App Review rejection is, "" when there is none or the messages were not read.
func appStoreSources(ctx context.Context, app string, session func() *webSession, want pick) (sources []Source, turn string) {
	list := func(name string, item func(string, attributes) Item, args ...string) {
		if want(name) {
			items, err := ascList(ctx, append(args, "--app", app), item)
			sources = append(sources, source(name, items, err))
		}
	}
	list(sourceReviews, reviewItem, "reviews", "list")
	list(sourceFeedback, testerItem, "testflight", "feedback", "list")
	list(sourceCrashes, testerItem, "testflight", "crashes", "list")
	if want(sourceAppReview) {
		messages, whose, err := appReview(ctx, app, session())
		sources, turn = append(sources, source(sourceAppReview, messages, err)), whose
	}
	return sources, turn
}

// attributes holds only what an item shows. A tester's email address is in the
// answer and is deliberately not here.
type attributes struct {
	CreatedDate string            `json:"createdDate"`
	Rating      int               `json:"rating"`
	Title       string            `json:"title"`
	Body        string            `json:"body"`
	Nickname    string            `json:"reviewerNickname"`
	Comment     string            `json:"comment"`
	DeviceModel string            `json:"deviceModel"`
	OSVersion   string            `json:"osVersion"`
	Screenshots []json.RawMessage `json:"screenshots"`
}

func reviewItem(id string, a attributes) Item {
	return Item{ID: id, Date: a.CreatedDate, Author: a.Nickname, Rating: a.Rating, Title: a.Title, Text: a.Body}
}

func testerItem(id string, a attributes) Item {
	it := Item{ID: id, Date: a.CreatedDate, Text: a.Comment, Device: strings.TrimSpace(a.DeviceModel + " " + a.OSVersion)}
	if n := len(a.Screenshots); n > 0 {
		it.Title = fmt.Sprintf("%d screenshots", n)
		if n == 1 {
			it.Title = "1 screenshot"
		}
	}
	return it
}

func ascList(ctx context.Context, args []string, item func(string, attributes) Item) ([]Item, error) {
	args = append(args, "--sort", "-createdDate", "--limit", listLimit, "--output", "json")
	raw, err := run(ctx, "asc", args...)
	if err != nil {
		return nil, err
	}
	var list struct {
		Data *[]struct {
			ID         string     `json:"id"`
			Attributes attributes `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("asc output: %w", err)
	}
	// Another shape would read as an empty list.
	if list.Data == nil {
		return nil, errors.New("asc output has no data")
	}
	items := []Item{}
	for _, d := range *list.Data {
		if d.ID == "" {
			return nil, errors.New("asc output has an entry without an id")
		}
		items = append(items, item(d.ID, d.Attributes))
	}
	return items, nil
}

// appReview reads the messages of the app's latest submission that still has
// issues, or else its latest one.
func appReview(ctx context.Context, app string, session *webSession) (items []Item, turn string, err error) {
	if session.err != nil {
		return nil, "", session.err
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	dir, err := os.MkdirTemp("", "app-review-*")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(dir)
	raw, err := run(ctx, "asc", "web", "review", "show", "--app", app, "--plain-text",
		"--pattern", noDownload, "--out", dir, "--output", "json")
	if err != nil {
		return nil, "", err
	}
	var show struct {
		AppID      string `json:"appId"`
		Submission struct {
			State string `json:"state"`
		} `json:"submission"`
		Threads []struct {
			Messages []struct {
				ID      string `json:"id"`
				Created string `json:"createdDate"`
				Text    string `json:"messageBodyPlain"`
				From    struct {
					Actor string `json:"actorType"`
				} `json:"fromActor"`
				Rejections []string `json:"rejectionIds"`
			} `json:"messages"`
			Rejections []struct {
				ID      string `json:"id"`
				Reasons []struct {
					Section     string `json:"reasonSection"`
					Description string `json:"reasonDescription"`
				} `json:"reasons"`
			} `json:"rejections"`
		} `json:"threads"`
	}
	if err := json.Unmarshal(raw, &show); err != nil {
		return nil, "", fmt.Errorf("asc output: %w", err)
	}
	if show.AppID == "" {
		return nil, "", errors.New("asc output has no appId")
	}
	items = []Item{}
	owed := false
	for _, t := range show.Threads {
		reasons := map[string][]string{}
		for _, r := range t.Rejections {
			for _, why := range r.Reasons {
				reasons[r.ID] = append(reasons[r.ID], why.Section+" "+why.Description)
			}
		}
		var newest, sender string
		for _, m := range t.Messages {
			if m.Created > newest {
				newest, sender = m.Created, m.From.Actor
			}
			it := Item{ID: m.ID, Date: m.Created, Author: "you", Text: m.Text}
			if m.From.Actor == "APPLE" {
				it.Author = "Apple"
			}
			var cited []string
			for _, id := range m.Rejections {
				cited = append(cited, reasons[id]...)
			}
			it.Title = strings.Join(cited, "; ")
			items = append(items, it)
		}
		owed = owed || sender == "APPLE"
	}
	// Newest first, like the other sources.
	slices.SortStableFunc(items, func(a, b Item) int { return strings.Compare(b.Date, a.Date) })
	if show.Submission.State == "UNRESOLVED_ISSUES" && len(items) > 0 {
		turn = turnApple
		if owed {
			turn = turnOwner
		}
	}
	return items, turn, nil
}
