package outside

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// Count is one number of a store's. From and To are the first and last day it
// covers, set for Google Play only.
type Count struct {
	Value int    `json:"value"`
	From  string `json:"from,omitempty"`
	To    string `json:"to,omitempty"`
	// ReadAt is per number, since one can be kept while another is read.
	ReadAt string `json:"read_at"`
}

// Testers are the testers who have the app installed from TestFlight. Only the
// counts are kept, never who they are.
type Testers struct {
	Ours   int    `json:"ours"`
	Others int    `json:"others"`
	ReadAt string `json:"read_at"`
}

// Numbers are what a store says about how many use an app. In a read state, a
// missing one means the store holds none. An unread one keeps each number that
// could not be read, with the time it was.
type Numbers struct {
	Retry
	State         string   `json:"state"`
	Why           string   `json:"why,omitempty"`
	NewDevices    *Count   `json:"new_devices,omitempty"`
	PageVisitors  *Count   `json:"page_visitors,omitempty"`
	ActiveDevices *Count   `json:"active_devices,omitempty"`
	Testers       *Testers `json:"testers,omitempty"`
}

// failed records why some of n could not be read.
func (n *Numbers) failed(err error) {
	if err == nil {
		return
	}
	if n.Why != "" {
		n.Why += "; "
	}
	n.State, n.Why = stateUnread, n.Why+err.Error()
}

// read stamps the numbers this read got, and keeps from prior those it could
// not get.
func (n *Numbers) read(stamp string, prior Numbers) {
	for _, at := range []struct {
		now **Count
		old *Count
	}{{&n.NewDevices, prior.NewDevices}, {&n.PageVisitors, prior.PageVisitors}, {&n.ActiveDevices, prior.ActiveDevices}} {
		if *at.now != nil {
			(*at.now).ReadAt = stamp
		} else if n.State == stateUnread {
			*at.now = at.old
		}
	}
	if n.Testers != nil {
		n.Testers.ReadAt = stamp
	} else if n.State == stateUnread {
		n.Testers = prior.Testers
	}
}

// testFlightNumbers counts the installed testers: ours are those in one of the
// app's internal groups and those whose address is in ours.
func testFlightNumbers(ctx context.Context, app string, ours []string) *Numbers {
	n := &Numbers{State: stateRead}
	testers, err := countTesters(ctx, app, ours)
	n.Testers = testers
	n.failed(err)
	return n
}

func countTesters(ctx context.Context, app string, ours []string) (*Testers, error) {
	groups, err := ascAnswer(ctx, "testflight", "groups", "list", "--app", app, "--paginate")
	if err != nil {
		return nil, err
	}
	var internal []string
	for _, g := range *groups.Data {
		if g.Attributes.Internal {
			internal = append(internal, g.ID)
		}
	}
	list, err := ascAnswer(ctx, "testflight", "testers", "list", "--app", app, "--include", "betaGroups", "--paginate")
	if err != nil {
		return nil, err
	}
	count := &Testers{}
	for _, t := range *list.Data {
		switch t.Attributes.Install {
		case "":
			return nil, errors.New("asc output has a tester without a state")
		case "INSTALLED":
		default:
			continue
		}
		// Without its groups an internal tester would count as someone else.
		in, ok := t.relatedIDs("betaGroups")
		if !ok {
			return nil, errors.New("asc output has a tester without its groups")
		}
		mine := slices.ContainsFunc(in, func(id string) bool { return slices.Contains(internal, id) })
		// A tester who joined by public link has no address.
		if email := t.Attributes.Email; email != "" {
			mine = mine || slices.ContainsFunc(ours, func(o string) bool { return strings.EqualFold(o, email) })
		}
		if mine {
			count.Ours++
		} else {
			count.Others++
		}
	}
	return count, nil
}
