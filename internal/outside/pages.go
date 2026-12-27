package outside

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// pageBytes bounds what is read of a page.
const pageBytes = 8 << 20

// pageSources reads what a public page says beside its status. A page that is
// not public has nothing to read; one that was not read is an unread source.
func pageSources(ctx context.Context, l listing, status, name, url string, parse func(string) ([]Item, error)) []Source {
	switch status {
	case statusNotPublic:
		return nil
	case statusUnread:
		return []Source{source(name, nil, errors.New("the page was not read"))}
	}
	body, code, err := getPage(ctx, url)
	if err == nil && code != http.StatusOK {
		err = fmt.Errorf("the page answered HTTP %d", code)
	}
	if err != nil {
		return []Source{source(name, nil, err)}
	}
	items, err := parse(body)
	return []Source{source(name, items, err)}
}

func getPage(ctx context.Context, url string) (body string, code int, err error) {
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", 0, err
	}
	// A consent or sign-in page behind a redirect answers 200 and would read as
	// public.
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, pageBytes))
	return string(raw), res.StatusCode, err
}

var (
	itchPost   = regexp.MustCompile(`<div id="post-(\d+)" class="community_post[ "]`)
	itchAuthor = regexp.MustCompile(`<span class="post_author"><a [^>]*>(.*?)</a>`)
	itchDate   = regexp.MustCompile(`<span class="post_date" title="([^"]+)"`)
	itchBody   = regexp.MustCompile(`(?s)<div class="post_body[^"]*"[^>]*>(.*?)</div><div class="post_footer"`)
	blockEnd   = regexp.MustCompile(`</p>|<br ?/?>|</li>`)
	tag        = regexp.MustCompile(`<[^>]*>`)
)

func plain(s string) string {
	s = tag.ReplaceAllString(blockEnd.ReplaceAllString(s, "$0\n"), "")
	return strings.TrimSpace(html.UnescapeString(s))
}

// itchComments reads the comments on a game page's first page, newest first.
func itchComments(page string) ([]Item, error) {
	// Without these, a page with comments off or a new layout would read as
	// having none.
	if !strings.Contains(page, `class="game_comments_widget`) || !strings.Contains(page, `class="community_post_list_widget`) {
		return nil, errors.New("no comments section on the page: comments are off or the layout changed")
	}
	starts := itchPost.FindAllStringSubmatchIndex(page, -1)
	items := []Item{}
	for i, at := range starts {
		end := len(page)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		post := page[at[0]:end]
		author, date, body := itchAuthor.FindStringSubmatch(post), itchDate.FindStringSubmatch(post), itchBody.FindStringSubmatch(post)
		// A removed post has no text to show.
		if body == nil {
			continue
		}
		if author == nil || date == nil {
			return nil, errors.New("a comment has no author or date: the page layout changed")
		}
		when, err := time.Parse("2006-01-02 15:04:05", date[1])
		if err != nil {
			return nil, fmt.Errorf("a comment's date is not understood: %w", err)
		}
		items = append(items, Item{ID: page[at[2]:at[3]], Date: when.Format(time.RFC3339), Author: plain(author[1]), Text: plain(body[1])})
	}
	if len(starts) > 0 && len(items) == 0 {
		return nil, errors.New("no comment on the page was understood: the layout changed")
	}
	return items, nil
}

var structured = regexp.MustCompile(`(?s)<script[^>]*type="application/ld\+json"[^>]*>(.*?)</script>`)

type ldNode struct {
	ID        string   `json:"@id"`
	Graph     []ldNode `json:"@graph"`
	Type      any      `json:"@type"`
	Aggregate *struct {
		Count int `json:"ratingCount"`
	} `json:"aggregateRating"`
	URL       string `json:"url"`
	Body      string `json:"reviewBody"`
	Published string `json:"datePublished"`
	Author    any    `json:"author"`
	Rating    *struct {
		Value float64 `json:"ratingValue"`
	} `json:"reviewRating"`
}

// tapTapReviews reads the reviews a game's review page publishes as structured
// data, for the game at gameURL.
func tapTapReviews(gameURL string) func(string) ([]Item, error) {
	return func(page string) ([]Item, error) {
		var game *ldNode
		items := []Item{}
		for _, m := range structured.FindAllStringSubmatch(page, -1) {
			var n ldNode
			if err := json.Unmarshal([]byte(m[1]), &n); err != nil {
				return nil, fmt.Errorf("the page's structured data: %w", err)
			}
			if n.ID == gameURL {
				game = &n
			}
			for _, r := range n.Graph {
				if r.Type != "Review" {
					continue
				}
				if r.URL == "" {
					return nil, errors.New("a review has no address: the page layout changed")
				}
				it := Item{ID: r.URL, Date: r.Published, Text: r.Body}
				if a, ok := r.Author.(map[string]any); ok {
					it.Author, _ = a["name"].(string)
				}
				if r.Rating != nil {
					it.Rating = int(r.Rating.Value)
				}
				items = append(items, it)
			}
		}
		if game == nil {
			return nil, errors.New("the page does not describe the game: the layout changed")
		}
		if game.Aggregate != nil && game.Aggregate.Count > 0 && len(items) == 0 {
			return nil, errors.New("the page counts ratings but lists no review")
		}
		return items, nil
	}
}
