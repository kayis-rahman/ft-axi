// The intent under test is the walk the captain approved for this job: a
// restyled still every 4 seconds and a 4-second clip from each still to the
// next, made in Flow without spending more credits than agreed.
package flowwalk

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
)

// The walk this was ported from had a 127.291667 s preview, 33 stills and 32
// clips, the last of them 3.29 s.
func TestAStillEveryFourSecondsAndAtTheEnd(t *testing.T) {
	marks := Marks(127.291667)
	if len(marks) != 33 || marks[1] != 4 || marks[31] != 124 || marks[32] != 127.291667 {
		t.Errorf("marks of 127.29 s: %v", marks)
	}
	// A second left over is not a clip of its own.
	if got := Marks(9); !slices.Equal(got, []float64{0, 4, 9}) {
		t.Errorf("marks of 9 s: %v", got)
	}
}

func TestEachClipRunsFromOneStillToTheNext(t *testing.T) {
	j, f := job(t, 3), &fakeFlow{price: 12}
	out, spent, err := runner(j, f).Clips(context.Background(), 100)
	if err != nil || results(out) != "made, made" || spent != 24 || f.approved != 2 {
		t.Fatalf("outcomes %v, spent %d, approved %d, error %v", out, spent, f.approved, err)
	}
	if len(f.uploads) != 3 || len(f.prompts) != 2 {
		t.Fatalf("uploaded %v and sent %d prompts", f.uploads, len(f.prompts))
	}
	for i, p := range f.prompts {
		want := f.uploads[i] + " is the first frame and " + f.uploads[i+1] + " is the last frame."
		if !strings.Contains(p, "one 4 second") || !strings.Contains(p, want) || !strings.Contains(p, "a video model") {
			t.Errorf("clip %d asked for %q", i, p)
		}
	}
	for i := range 2 {
		if b, err := os.ReadFile(j.Clip(i)); err != nil || string(b) != mp4 {
			t.Errorf("clip %d holds %q: %v", i, b, err)
		}
	}
	// Run again, there is nothing to pay for.
	out, spent, err = runner(j, f).Clips(context.Background(), 100)
	if err != nil || results(out) != "kept, kept" || spent != 0 || f.approved != 2 {
		t.Errorf("second run: %v, spent %d, approved %d, error %v", out, spent, f.approved, err)
	}
}

// Flow asked 24 credits for an 8-second clip where the walk's 4-second clips
// cost 12: any price but the job's is left unapproved and ends the run.
func TestOnlyTheJobsPriceIsApproved(t *testing.T) {
	for price, says := range map[int]string{
		24:  `Flow asked "costing 24 credits?"`,
		120: `Flow asked "costing 120 credits?"`,
		0:   "Flow showed no price",
	} {
		j, f := job(t, 3), &fakeFlow{price: price}
		_, spent, err := runner(j, f).Clips(context.Background(), 1000)
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("price %d: error %v", price, err)
		}
		if f.approved != 0 || spent != 0 || len(f.prompts) != 1 || Exists(j.Sent(0)) {
			t.Errorf("price %d: approved %d, spent %d, %d prompts", price, f.approved, spent, len(f.prompts))
		}
	}
}

func TestARunStaysWithinItsCredits(t *testing.T) {
	j, f := job(t, 4), &fakeFlow{price: 12}
	_, spent, err := runner(j, f).Clips(context.Background(), 30)
	if err == nil || !strings.Contains(err.Error(), "--max-credits 30") || spent != 24 || f.approved != 2 {
		t.Errorf("spent %d, approved %d, error %v", spent, f.approved, err)
	}
}

func TestAPaidClipIsNeverPaidForTwice(t *testing.T) {
	j, f := job(t, 2), &fakeFlow{price: 12, noVideo: true}
	out, spent, err := runner(j, f).Clips(context.Background(), 100)
	if err != nil || results(out) != "failed" || spent != 12 {
		t.Fatalf("outcomes %v, spent %d, error %v", out, spent, err)
	}
	out, spent, err = runner(j, f).Clips(context.Background(), 100)
	if err != nil || results(out) != "sent, not downloaded" || spent != 0 || f.approved != 1 || len(f.prompts) != 1 {
		t.Errorf("second run: %v, spent %d, approved %d, error %v", out, spent, f.approved, err)
	}
}
