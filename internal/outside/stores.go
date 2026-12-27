package outside

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings"
)

const (
	appStore   = "App Store"
	googlePlay = "Google Play"
	itchIO     = "itch.io"
	tapTap     = "TapTap"

	statusPublic    = "public"
	statusNotPublic = "not public"
	statusUnread    = "unread"

	pageTimeout = 30 * time.Second
)

// listing is one app's page on one store.
type listing struct {
	app, store string
	// ascID is the App Store Connect app ID, set for the App Store only. Every
	// other store is read through its public page.
	ascID string
	// playPackage is set for Google Play only.
	playPackage string
	url         string
}

// listings is one listing for each store each app is on, in the apps' order.
func listings(apps []settings.App) []listing {
	var all []listing
	for _, a := range apps {
		if a.AppStoreID != "" {
			all = append(all, listing{app: a.Name, store: appStore, ascID: a.AppStoreID, url: "https://apps.apple.com/app/id" + a.AppStoreID})
		}
		if a.PlayPackage != "" {
			all = append(all, listing{app: a.Name, store: googlePlay, playPackage: a.PlayPackage, url: "https://play.google.com/store/apps/details?id=" + a.PlayPackage})
		}
		if a.ItchURL != "" {
			all = append(all, listing{app: a.Name, store: itchIO, url: a.ItchURL})
		}
		if a.TapTapID != "" {
			all = append(all, listing{app: a.Name, store: tapTap, url: "https://www.taptap.io/app/" + a.TapTapID})
		}
	}
	return all
}

// StoreStatus is what one listing showed and when.
type StoreStatus struct {
	App    string `json:"app"`
	Store  string `json:"store"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	ReadAt string `json:"read_at"`
	URL    string `json:"url"`
}

// Stores reads every listing of the apps at once and returns them in the order
// of listings. A listing that cannot be read is "unread" with why, never "not
// public". The error counts the unread ones; the statuses are complete either
// way.
func Stores(ctx context.Context, apps []settings.App) ([]StoreStatus, error) {
	each := listings(apps)
	all := make([]StoreStatus, len(each))
	var wait sync.WaitGroup
	for i, l := range each {
		wait.Add(1)
		go func() {
			defer wait.Done()
			all[i] = readListing(ctx, l)
		}()
	}
	wait.Wait()
	unread := 0
	for _, s := range all {
		if s.Status == statusUnread {
			unread++
		}
	}
	if unread > 0 {
		return all, fmt.Errorf("%d of %d listings not read", unread, len(all))
	}
	return all, nil
}

func readListing(ctx context.Context, l listing) StoreStatus {
	s := StoreStatus{App: l.app, Store: l.store, URL: l.url}
	var err error
	if l.ascID != "" {
		s.Status, s.Detail, err = readAppStore(ctx, l.ascID)
	} else {
		s.Status, err = readPage(ctx, l.url)
		s.Detail = "public page only"
		if l.store == googlePlay {
			s.Detail += "; review and track state need a Play key"
		}
	}
	if err != nil {
		s.Status, s.Detail = statusUnread, err.Error()
	}
	s.ReadAt = time.Now().UTC().Format(time.RFC3339)
	return s
}

func readAppStore(ctx context.Context, id string) (status, detail string, err error) {
	r, err := reviewStatus(ctx, id, "")
	if err != nil {
		return "", "", err
	}
	if r.Version == nil {
		return "no version", r.submission(), nil
	}
	return r.Version.State, fmt.Sprintf("version %s, %s", r.Version.Version, r.submission()), nil
}

// readPage asks for a store's public page, with no sign-in or key.
func readPage(ctx context.Context, url string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	// A consent or sign-in page behind a redirect answers 200 and would read as
	// public.
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return statusPublic, nil
	case http.StatusNotFound:
		return statusNotPublic, nil
	}
	return "", fmt.Errorf("the page answered HTTP %d", res.StatusCode)
}
