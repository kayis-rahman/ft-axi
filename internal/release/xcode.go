package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/kayis-rahman/ft-axi/internal/outside"
)

// ErrCounterAbove refuses a number below Xcode Cloud's next build number,
// which Apple only ever raises.
var ErrCounterAbove = errors.New("Xcode Cloud's next build number is already above this commit's")

// SetXcodeNumber makes number the next build number of the Xcode Cloud product
// and returns the one it had. A counter already at number is left as it is, as
// asc refuses to set a value that is not above the current one.
//
// Apple offers the counter only to a signed-in web session, not to an API key.
func SetXcodeNumber(ctx context.Context, product string, number int) (previous int, err error) {
	if err := outside.WebSession(ctx); err != nil {
		return 0, err
	}
	previous, err = xcodeNumber(ctx, "show", product)
	switch {
	case err != nil:
		return 0, err
	case previous > number:
		return previous, fmt.Errorf("%w: it is %d and the commit's is %d", ErrCounterAbove, previous, number)
	case previous == number:
		return previous, nil
	}
	set, err := xcodeNumber(ctx, "set", product, "--value", strconv.Itoa(number), "--confirm")
	if err != nil {
		return previous, fmt.Errorf("setting the next build number to %d: %w", number, err)
	}
	if set != number {
		return previous, fmt.Errorf("asc reports the next build number as %d after setting %d", set, number)
	}
	return previous, nil
}

// xcodeNumber runs one asc next-build-number action and returns the number it
// reports.
func xcodeNumber(ctx context.Context, action, product string, more ...string) (int, error) {
	args := append([]string{"web", "xcode-cloud", "settings", "next-build-number", action,
		"--product-id", product, "--output", "json"}, more...)
	raw, err := outside.ASC(ctx, args...)
	if err != nil {
		return 0, err
	}
	var result struct {
		Next int `json:"nextBuildNumber"`
	}
	// Another shape would read as a counter of 0, below every number.
	if err := json.Unmarshal(raw, &result); err != nil || result.Next <= 0 {
		return 0, errors.New("asc output has no nextBuildNumber")
	}
	return result.Next, nil
}
