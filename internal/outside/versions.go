package outside

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

// statePending is a store whose versions this Mac cannot read. It is not a
// failed read, so it is not counted as one.
const (
	statePending = "pending"
	pendingPlay  = "Google Play versions need a Play key"
)

// Version is one build as a store holds it. Date is when it was uploaded, set
// for an App Store nightly only. On Google Play, Version is the release's name
// and Build its version code.
type Version struct {
	Version string `json:"version"`
	Build   string `json:"build,omitempty"`
	Date    string `json:"date,omitempty"`
}

// String is the version with its build, "" for none.
func (v *Version) String() string {
	switch {
	case v == nil:
		return ""
	case v.Build == "":
		return v.Version
	}
	return v.Version + " (" + v.Build + ")"
}

// Versions are an app's newest build sent to testers and the one released to
// the public. In a read state, a missing one means the store holds none. An
// unread one keeps what was last read, as a Source does.
//
// It is not a Source: a panel lists every source's items as messages.
type Versions struct {
	Retry
	State      string   `json:"state"`
	Why        string   `json:"why,omitempty"`
	ReadAt     string   `json:"read_at,omitempty"`
	Stale      bool     `json:"stale,omitempty"`
	Nightly    *Version `json:"nightly,omitempty"`
	Production *Version `json:"production,omitempty"`
}

func appStoreVersions(ctx context.Context, app string) *Versions {
	nightly, err := nightlyBuild(ctx, app)
	var production *Version
	if err == nil {
		production, err = releasedVersion(ctx, app)
	}
	if err != nil {
		return &Versions{State: stateUnread, Why: err.Error()}
	}
	return &Versions{State: stateRead, Nightly: nightly, Production: production}
}

// resource is one entry of an App Store Connect answer, with what the version
// and tester reads use of it.
type resource struct {
	Type       string `json:"type"`
	ID         string `json:"id"`
	Attributes struct {
		// A build's number, or a pre-release version's version.
		Version       string `json:"version"`
		Uploaded      string `json:"uploadedDate"`
		VersionString string `json:"versionString"`
		Created       string `json:"createdDate"`
		State         string `json:"appVersionState"`
		OldState      string `json:"appStoreState"`
		// A beta group's and a beta tester's. The address is compared and never
		// kept.
		Internal bool   `json:"isInternalGroup"`
		Email    string `json:"email"`
		Install  string `json:"state"`
	} `json:"attributes"`
	Relationships map[string]struct {
		// An object or a list, by the relationship.
		Data json.RawMessage `json:"data"`
	} `json:"relationships"`
}

type answer struct {
	Data     *[]resource `json:"data"`
	Included []resource  `json:"included"`
}

func ascAnswer(ctx context.Context, args ...string) (answer, error) {
	var a answer
	raw, err := run(ctx, "asc", append(args, "--output", "json")...)
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, fmt.Errorf("asc output: %w", err)
	}
	// Another shape would read as no version.
	if a.Data == nil {
		return a, errors.New("asc output has no data")
	}
	return a, nil
}

// related is the included entry r points to by the named relationship.
func (a answer) related(r resource, name string) (resource, bool) {
	var to struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	if json.Unmarshal(r.Relationships[name].Data, &to) != nil {
		return resource{}, false
	}
	i := slices.IndexFunc(a.Included, func(in resource) bool { return in.Type == to.Type && in.ID == to.ID })
	if i < 0 {
		return resource{}, false
	}
	return a.Included[i], true
}

// nightlyBuild is the newest iOS build testers can have: processed and not
// expired. nil when there is none.
func nightlyBuild(ctx context.Context, app string) (*Version, error) {
	a, err := ascAnswer(ctx, "builds", "list", "--app", app, "--platform", "IOS",
		"--processing-state", "VALID", "--exclude-expired", "--sort", "-uploadedDate",
		"--limit", "1", "--include", "preReleaseVersion")
	if err != nil || len(*a.Data) == 0 {
		return nil, err
	}
	build := (*a.Data)[0]
	pre, ok := a.related(build, "preReleaseVersion")
	if !ok {
		return nil, errors.New("asc output has a build without its version")
	}
	return &Version{Version: pre.Attributes.Version, Build: build.Attributes.Version, Date: build.Attributes.Uploaded}, nil
}

// releasedVersion is the iOS version on sale, nil before the first release.
// Apple may give a live version only the older state, and leaves that one on
// versions since replaced, so the newer state wins where there is one.
func releasedVersion(ctx context.Context, app string) (*Version, error) {
	a, err := ascAnswer(ctx, "versions", "list", "--app", app, "--platform", "IOS", "--include", "build", "--paginate")
	if err != nil {
		return nil, err
	}
	var live *resource
	var newest time.Time
	for _, v := range *a.Data {
		at := v.Attributes
		if at.State != "READY_FOR_DISTRIBUTION" && !(at.State == "" && at.OldState == "READY_FOR_SALE") {
			continue
		}
		// The offsets differ between summer and winter, so the text does not sort.
		created, err := time.Parse(time.RFC3339, at.Created)
		if err != nil {
			return nil, fmt.Errorf("asc output: %w", err)
		}
		if live == nil || created.After(newest) {
			live, newest = &v, created
		}
	}
	if live == nil {
		return nil, nil
	}
	build, _ := a.related(*live, "build")
	return &Version{Version: live.Attributes.VersionString, Build: build.Attributes.Version}, nil
}

// relatedIDs are the IDs r points to by the named list relationship; false
// when the answer does not say.
func (r resource) relatedIDs(name string) (ids []string, ok bool) {
	var to []struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(r.Relationships[name].Data, &to) != nil || to == nil {
		return nil, false
	}
	for _, t := range to {
		ids = append(ids, t.ID)
	}
	return ids, true
}
