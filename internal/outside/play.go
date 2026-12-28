package outside

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/csv"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

// Google Play is read with a service account key. Every request but the token
// exchange is a GET: the Developer API has no read-only scope, so the code is
// what keeps this from writing.
const (
	playAPI    = "https://androidpublisher.googleapis.com/androidpublisher/v3/applications/"
	storageAPI = "https://storage.googleapis.com/storage/v1/b/"
	playScopes = "https://www.googleapis.com/auth/androidpublisher https://www.googleapis.com/auth/devstorage.read_only"

	// reviewLimit is as many reviews as one page of an App Store list holds.
	reviewLimit = 200

	lifecyclePrefix = "RELEASE_LIFECYCLE_STATE_"
)

// playTracks are the tracks every app has, by their API names ("alpha" is
// closed testing, "beta" open testing). Listing an app's custom tracks would
// need an edit, which is a write.
var playTracks = []string{"production", "beta", "alpha", "internal"}

// PlayAccess is where one Mac's Play key is and which bucket holds the
// account's reports.
type PlayAccess struct {
	KeyFile string
	Bucket  string
}

// playToken is one access token for the whole read.
type playToken struct {
	value string
	err   error
}

// newPlayToken signs the key's assertion and exchanges it. No error carries
// anything of the key.
func newPlayToken(ctx context.Context, keyFile string, now time.Time) playToken {
	raw, err := os.ReadFile(keyFile)
	if err != nil {
		return playToken{err: fmt.Errorf("the Play key file: %w", err)}
	}
	var key struct {
		Email    string `json:"client_email"`
		Private  string `json:"private_key"`
		TokenURI string `json:"token_uri"`
	}
	bad := playToken{err: errors.New("the Play key file is not a service account key")}
	if json.Unmarshal(raw, &key) != nil || key.Email == "" || key.TokenURI == "" {
		return bad
	}
	block, _ := pem.Decode([]byte(key.Private))
	if block == nil {
		return bad
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	private, ok := parsed.(*rsa.PrivateKey)
	if err != nil || !ok {
		return bad
	}
	claims, err := json.Marshal(map[string]any{"iss": key.Email, "scope": playScopes, "aud": key.TokenURI,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	if err != nil {
		return playToken{err: err}
	}
	encode := base64.RawURLEncoding.EncodeToString
	signed := encode([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + encode(claims)
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, private, crypto.SHA256, digest[:])
	if err != nil {
		return bad
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {signed + "." + encode(signature)}}
	body, err := playDo(ctx, http.MethodPost, key.TokenURI, "", strings.NewReader(form.Encode()))
	if err != nil {
		return playToken{err: fmt.Errorf("Google did not accept the Play key: %w", err)}
	}
	var answer struct {
		Token string `json:"access_token"`
	}
	if json.Unmarshal(body, &answer) != nil || answer.Token == "" {
		return playToken{err: errors.New("Google's answer to the Play key has no access token")}
	}
	return playToken{value: answer.Token}
}

func playDo(ctx context.Context, method, address, token string, send io.Reader) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, address, send)
	if err != nil {
		return nil, err
	}
	if send != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, pageBytes))
	if err != nil {
		return nil, err
	}
	// A track with no release answers 204.
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusNoContent {
		return nil, fmt.Errorf("Google answered HTTP %d%s", res.StatusCode, googleMessage(body))
	}
	return body, nil
}

// googleMessage is what a Google API error says, "" when it says nothing
// understood. The token endpoint and the APIs shape it differently.
func googleMessage(body []byte) string {
	var answer struct {
		Error       json.RawMessage `json:"error"`
		Description string          `json:"error_description"`
	}
	if json.Unmarshal(body, &answer) != nil {
		return ""
	}
	var api struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(answer.Error, &api) == nil && api.Message != "" {
		return ": " + api.Message
	}
	if answer.Description != "" {
		return ": " + answer.Description
	}
	return ""
}

// playSources reads those of a listing's releases, reviews and versions that
// want picks; versions is nil when not picked. pending names the releases that
// are not yet out, such as "production IN_REVIEW".
func playSources(ctx context.Context, access PlayAccess, pkg string, token func() playToken, want pick) (sources []Source, pending string, versions *Versions) {
	// The releases and the versions come from the same answers.
	releases := sync.OnceValues(func() ([]playRelease, error) {
		t := token()
		if t.err != nil {
			return nil, t.err
		}
		return playReleases(ctx, t.value, pkg)
	})
	if want(sourceVersions) {
		versions = playVersions(releases())
	}
	if want(sourceReleases) {
		all, err := releases()
		items, waiting := releaseItems(all)
		sources, pending = append(sources, source(sourceReleases, items, err)), strings.Join(waiting, ", ")
	}
	if want(sourceReviews) {
		var items []Item
		t := token()
		err := t.err
		if err == nil {
			items, err = playReviews(ctx, t.value, access.Bucket, pkg)
		}
		sources = append(sources, source(sourceReviews, items, err))
	}
	return sources, pending, versions
}

// playRelease is one release on a track, with its version codes.
type playRelease struct {
	track, name, state string
	codes              []int
}

func playReleases(ctx context.Context, token, pkg string) (all []playRelease, err error) {
	for _, track := range playTracks {
		body, err := playDo(ctx, http.MethodGet, playAPI+url.PathEscape(pkg)+"/tracks/"+track+"/releases", token, nil)
		if err != nil {
			return nil, fmt.Errorf("the %s track: %w", track, err)
		}
		if len(body) == 0 {
			continue
		}
		var answer struct {
			Releases []struct {
				Name      string `json:"releaseName"`
				State     string `json:"releaseLifecycleState"`
				Artifacts []struct {
					Version int `json:"versionCode"`
				} `json:"activeArtifacts"`
			} `json:"releases"`
		}
		if err := json.Unmarshal(body, &answer); err != nil {
			return nil, fmt.Errorf("the %s track's answer: %w", track, err)
		}
		for _, r := range answer.Releases {
			state, ok := strings.CutPrefix(r.State, lifecyclePrefix)
			if !ok {
				return nil, fmt.Errorf("the %s track's answer has a release without a state", track)
			}
			release := playRelease{track: track, name: r.Name, state: state}
			for _, a := range r.Artifacts {
				release.codes = append(release.codes, a.Version)
			}
			all = append(all, release)
		}
	}
	return all, nil
}

func releaseItems(releases []playRelease) (items []Item, pending []string) {
	items = []Item{}
	for _, r := range releases {
		var codes []string
		for _, c := range r.codes {
			codes = append(codes, strconv.Itoa(c))
		}
		// The state is part of the ID so that a change of it reads as new.
		id := strings.Join([]string{r.track, r.name, strings.Join(codes, ","), r.state}, "/")
		items = append(items, Item{ID: id, Title: r.track + " " + r.name, Text: r.state})
		if r.state != "PUBLISHED" && r.state != "DRAFT" {
			pending = append(pending, r.track+" "+r.state)
		}
	}
	return items, pending
}

// playVersions takes, of the published releases, the one with the highest
// version code on the production track and on the testing tracks. The answers
// hold no upload date.
func playVersions(releases []playRelease, err error) *Versions {
	if err != nil {
		return &Versions{State: stateUnread, Why: err.Error()}
	}
	v := &Versions{State: stateRead}
	var nightly, production int
	for _, r := range releases {
		if r.state != "PUBLISHED" {
			continue
		}
		newest, to := &nightly, &v.Nightly
		if r.track == "production" {
			newest, to = &production, &v.Production
		}
		for _, code := range r.codes {
			if code > *newest {
				*newest, *to = code, &Version{Version: r.name, Build: strconv.Itoa(code)}
			}
		}
	}
	return v
}

// playReviews reads the monthly review reports, newest month first, until it has
// reviewLimit reviews. Google writes them 3 to 7 days late.
func playReviews(ctx context.Context, token, bucket, pkg string) ([]Item, error) {
	if bucket == "" {
		return nil, errors.New("stores play_reports_bucket is not set")
	}
	objects := storageAPI + url.PathEscape(bucket) + "/o"
	query := url.Values{"prefix": {"reviews/reviews_" + pkg + "_"}}
	var months []string
	for {
		body, err := playDo(ctx, http.MethodGet, objects+"?"+query.Encode(), token, nil)
		if err != nil {
			return nil, fmt.Errorf("the list of review reports: %w", err)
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
			return nil, errors.New("the list of review reports is not understood")
		}
		for _, o := range list.Items {
			if strings.HasSuffix(o.Name, ".csv") {
				months = append(months, o.Name)
			}
		}
		if list.Next == "" {
			break
		}
		query.Set("pageToken", list.Next)
	}
	// Names end in YYYYMM.
	slices.Sort(months)
	slices.Reverse(months)
	items := []Item{}
	have := map[string]bool{}
	for _, name := range months {
		if len(items) >= reviewLimit {
			break
		}
		body, err := playDo(ctx, http.MethodGet, objects+"/"+url.PathEscape(name)+"?alt=media", token, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		month, err := reviewReport(body)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		// A review edited in a later month is in both reports; the newer one is
		// read first.
		for _, it := range month {
			if !have[it.ID] {
				have[it.ID] = true
				items = append(items, it)
			}
		}
	}
	slices.SortStableFunc(items, func(a, b Item) int { return strings.Compare(b.Date, a.Date) })
	return items[:min(len(items), reviewLimit)], nil
}

// reviewReport reads one monthly CSV, which Google writes in UTF-16.
func reviewReport(raw []byte) ([]Item, error) {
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
	rows, err := csv.NewReader(strings.NewReader(string(utf16.Decode(units)))).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("the report has no header")
	}
	column := map[string]int{}
	for i, name := range rows[0] {
		column[name] = i
	}
	const (
		submitted = "Review Submit Millis Since Epoch"
		updated   = "Review Last Update Millis Since Epoch"
		rating    = "Star Rating"
		device    = "Device"
		title     = "Review Title"
		text      = "Review Text"
		link      = "Review Link"
	)
	for _, name := range []string{submitted, updated, rating, device, title, text, link} {
		if _, ok := column[name]; !ok {
			return nil, fmt.Errorf("the report has no %q column: its layout changed", name)
		}
	}
	items := []Item{}
	for _, row := range rows[1:] {
		get := func(name string) string { return row[column[name]] }
		millis, errMillis := strconv.ParseInt(get(updated), 10, 64)
		stars, errStars := strconv.Atoi(get(rating))
		if errMillis != nil || errStars != nil || get(submitted) == "" {
			return nil, errors.New("a review has no time or rating: the report's layout changed")
		}
		// A rating with no text has no link.
		id := get(submitted) + " " + get(device)
		if u, err := url.Parse(get(link)); err == nil && u.Query().Get("reviewId") != "" {
			id = u.Query().Get("reviewId")
		}
		items = append(items, Item{ID: id, Date: time.UnixMilli(millis).UTC().Format(time.RFC3339),
			Rating: stars, Title: get(title), Text: get(text), Device: get(device)})
	}
	return items, nil
}
