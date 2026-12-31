package ci

import (
	"math"
	"strings"
)

// UsageItem is one line of GitHub's billing usage report.
type UsageItem struct {
	Product  string  `json:"product"`
	SKU      string  `json:"sku"`
	Unit     string  `json:"unitType"`
	Quantity float64 `json:"quantity"`
	Gross    float64 `json:"grossAmount"`
	Repo     string  `json:"repositoryName"`
}

// Usage is what draws on the plan's included Actions minutes and shared
// storage.
type Usage struct {
	// Minutes are Linux minutes of the price of what ran.
	Minutes int
	// GBHours is the storage of Actions artifacts and Packages.
	GBHours float64
	// The repository using most of each, and how much; "" when none used any.
	MinutesRepo      string
	RepoMinutes      int
	GBHoursRepo      string
	RepoGBHoursTotal float64
}

// CountUsage leaves out the repositories in public, which run and store free.
func CountUsage(items []UsageItem, public map[string]bool) Usage {
	var dollars, gbHours float64
	byDollars, byGBHours := map[string]float64{}, map[string]float64{}
	for _, i := range items {
		if public[i.Repo] {
			continue
		}
		actions := strings.EqualFold(i.Product, "actions")
		switch {
		case actions && strings.EqualFold(i.Unit, "minutes"):
			dollars += max(i.Gross, 0)
			byDollars[i.Repo] += max(i.Gross, 0)
		// The Actions cache has an allowance of its own and Git LFS another.
		case strings.EqualFold(i.Unit, "GigabyteHours") &&
			(actions && strings.EqualFold(i.SKU, "Actions storage") || strings.EqualFold(i.Product, "packages")):
			gbHours += i.Quantity
			byGBHours[i.Repo] += i.Quantity
		}
	}
	u := Usage{Minutes: linuxMinutes(dollars), GBHours: gbHours}
	var most float64
	u.MinutesRepo, most = largest(byDollars)
	u.RepoMinutes = linuxMinutes(most)
	u.GBHoursRepo, u.RepoGBHoursTotal = largest(byGBHours)
	return u
}

// The tolerance takes out float error before rounding up.
func linuxMinutes(dollars float64) int { return int(math.Ceil(dollars/linuxMinute - 1e-6)) }

// largest takes the first name in order of equal ones, so an answer does not
// differ from run to run.
func largest(by map[string]float64) (name string, most float64) {
	for n, v := range by {
		if n != "" && (v > most || v == most && v > 0 && n < name) {
			name, most = n, v
		}
	}
	return name, most
}
