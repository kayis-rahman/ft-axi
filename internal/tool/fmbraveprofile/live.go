package fmbraveprofile

import (
	"context"

	"github.com/kayis-rahman/ft-axi/internal/braveprofile"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Live is each profile's Brave and how many tabs are listed in it.
func live(d *toon.Doc) {
	if err := use(); err != nil {
		d.Field("browser_settings", err.Error())
		return
	}
	state := braveprofile.Status(context.Background())
	tabs, err := braveprofile.ListedTabs()
	var rows [][]any
	up := 0
	for _, n := range braveprofile.Names() {
		s := "down"
		if state[n].Up {
			s = "up"
			if braveprofile.Mode(context.Background(), n) == "window" {
				s = "up, window"
			}
			up++
		}
		var count any = tabs[n]
		if err != nil {
			count = "unreadable"
		}
		rows = append(rows, []any{n, state[n].Port, s, count})
	}
	d.Field("browsers_up", up)
	d.Table("profiles", "no profiles", []string{"name", "port", "state", "tabs"}, rows)
}
