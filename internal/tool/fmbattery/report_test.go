// Intent (the captain's ask): each warning also reaches them off the Mac, as a
// comment on one issue in a private repository, never a public one.
package fmbattery

import (
	"bytes"
	"os"
	"slices"
	"testing"
)

func reporting(t *testing.T) *computer {
	t.Helper()
	c := newComputer(t)
	if err := os.WriteFile(c.target, []byte(`{"repo": "example/private", "issue": 7}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *computer) comments() []string {
	var bodies []string
	for _, ran := range c.ran {
		if len(ran) > 2 && ran[0] == "gh-axi" && ran[1] == "issue" {
			if !slices.Equal(ran[:len(ran)-1], []string{"gh-axi", "issue", "comment", "7", "-R", "example/private", "--body"}) {
				return []string{"wrong command"}
			}
			bodies = append(bodies, ran[len(ran)-1])
		}
	}
	return bodies
}

func TestEachWarningIsCommentedOnce(t *testing.T) {
	c := reporting(t)
	var posted []string
	for percent := 20; percent >= 9; percent-- {
		c.tick(t, onBattery(t, percent))
		posted = append(posted, c.comments()...)
	}
	want := []string{"Battery at 15%. Plug in the charger.", "Battery at 12%. Plug in the charger."}
	if !slices.Equal(posted, want) {
		t.Errorf("commented %q, want %q", posted, want)
	}
}

func TestNothingIsCommentedOnAPublicRepository(t *testing.T) {
	c := reporting(t)
	c.private, c.text = "false", onBattery(t, 15)
	if code := run([]string{"tick"}, c.mac, &bytes.Buffer{}); code != 1 || c.comments() != nil {
		t.Errorf("exit %d, commented %q", code, c.comments())
	}
}

func TestAFailedCommentIsTriedAgainWithoutRingingAgain(t *testing.T) {
	c := reporting(t)
	c.fails, c.text = "gh-axi", onBattery(t, 15)
	if code := run([]string{"tick"}, c.mac, &bytes.Buffer{}); code != 1 {
		t.Errorf("a failed comment exited %d, want 1", code)
	}
	c.fails = ""
	if rang := c.tick(t, onBattery(t, 14)); rang != nil {
		t.Errorf("rang again: %q", rang)
	}
	if got := c.comments(); !slices.Equal(got, []string{"Battery at 14%. Plug in the charger."}) {
		t.Errorf("the retry commented %q", got)
	}
	c.tick(t, onBattery(t, 14))
	if got := c.comments(); got != nil {
		t.Errorf("commented again: %q", got)
	}
}

func TestTheTestCommentSaysItIsATest(t *testing.T) {
	c := reporting(t)
	if code := run([]string{"report-test"}, c.mac, &bytes.Buffer{}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if got := c.comments(); !slices.Equal(got, []string{"TEST, not a real warning: the battery alert can post here."}) {
		t.Errorf("commented %q", got)
	}
}
