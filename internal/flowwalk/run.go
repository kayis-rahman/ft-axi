package flowwalk

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

// Runner makes a job's stills and clips on a Flow page.
type Runner struct {
	Job     *Job
	Browser Browser
	// Sleep waits between looks at the page; nil is the real clock.
	Sleep func(context.Context, time.Duration) error
	// Note is told each thing as it happens: a run takes hours.
	Note func(string)
}

// Outcome is one still or clip after a run.
type Outcome struct {
	Index  int
	Result string // "made", "kept", "failed" or "sent, not downloaded"
	Detail string
}

// A run that fails this often in a row is failing for one reason, such as a
// signed-out profile or a used-up daily limit.
const giveUp = 3

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (r *Runner) page() page {
	p := page{run: r.Browser, sleep: r.Sleep}
	if p.sleep == nil {
		p.sleep = sleep
	}
	return p
}

func (r *Runner) note(format string, args ...any) {
	if r.Note != nil {
		r.Note(fmt.Sprintf(format, args...))
	}
}

// Lock keeps a second run from working on the same job, which could pay for one
// clip twice. It lasts until release is called or the process ends.
func (j *Job) Lock() (release func(), err error) {
	if err := os.MkdirAll(j.Work, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(j.Work, "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another run is working on %s", j.Work)
	}
	return func() { f.Close() }, nil
}

var extension = regexp.MustCompile(`\.[A-Za-z0-9]+$`)

// uploaded makes sure Flow has each file under a name of its own. The name holds
// the content's hash, so a retaken still is never mistaken for the old one.
func (r *Runner) uploaded(ctx context.Context, files []string) (map[string]string, error) {
	record := filepath.Join(r.Job.Work, "uploaded.json")
	had := map[string]bool{}
	if b, err := os.ReadFile(record); err == nil {
		if err := json.Unmarshal(b, &had); err != nil {
			return nil, fmt.Errorf("%s: %w", record, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	dir := filepath.Join(r.Job.Work, "upload")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	names := map[string]string{}
	var missing []string
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		name := fmt.Sprintf("%s-%x%s", r.Job.ID, sum[:4], extension.FindString(file))
		names[file] = name
		if had[name] {
			continue
		}
		had[name] = true
		copied := filepath.Join(dir, name)
		if err := os.WriteFile(copied, data, 0o644); err != nil {
			return nil, err
		}
		missing = append(missing, copied)
	}
	if len(missing) == 0 {
		return names, nil
	}
	r.note("uploading %d pictures", len(missing))
	p := r.page()
	if err := p.fresh(ctx); err != nil {
		return nil, err
	}
	if err := p.upload(ctx, missing); err != nil {
		return nil, err
	}
	b, err := json.Marshal(had)
	if err != nil {
		return nil, err
	}
	return names, os.WriteFile(record, b, 0o644)
}

func (r *Runner) screenshot(ctx context.Context, name string) string {
	path := filepath.Join(r.Job.Work, name)
	if _, err := r.Browser(ctx, "screenshot", path); err != nil {
		return ""
	}
	return path
}

// Stills cuts the preview's frame at each mark and restyles those not yet made.
// Image edits cost no credits but count against Flow's daily image limit.
func (r *Runner) Stills(ctx context.Context) ([]Outcome, error) {
	j := r.Job
	marks, err := j.Marks()
	if err != nil {
		return nil, err
	}
	if err := j.checkStills(marks); err != nil {
		return nil, err
	}
	var files []string
	for i, t := range marks {
		if Exists(j.Styled(i)) {
			continue
		}
		if i == len(marks)-1 {
			t -= 0.1 // there is no frame at the very end
		}
		if err := ffmpeg("", "-ss", fmt.Sprintf("%.3f", t), "-i", j.Video, "-frames:v", "1", "-vf", "scale=1280:720", "-update", "1", j.Shot(i)); err != nil {
			return nil, err
		}
		files = append(files, j.Shot(i), j.Stills[i].Look)
	}
	names, err := r.uploaded(ctx, files)
	if err != nil {
		return nil, err
	}
	var out []Outcome
	failed := 0
	for i := range marks {
		if Exists(j.Styled(i)) {
			out = append(out, Outcome{Index: i, Result: "kept"})
			continue
		}
		err := r.still(ctx, i, names[j.Shot(i)], names[j.Stills[i].Look])
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if err != nil {
			shot := r.screenshot(ctx, fmt.Sprintf("fail-still%02d.png", i))
			out = append(out, Outcome{Index: i, Result: "failed", Detail: err.Error() + " " + shot})
			r.note("still %02d failed: %v", i, err)
			if failed++; failed == giveUp {
				return out, fmt.Errorf("stopped after %d stills failed in a row: %w", giveUp, err)
			}
			continue
		}
		failed = 0
		out = append(out, Outcome{Index: i, Result: "made"})
		r.note("still %02d made", i)
	}
	return out, nil
}

func (r *Runner) still(ctx context.Context, i int, shot, look string) error {
	j, p := r.Job, r.page()
	if err := p.fresh(ctx); err != nil {
		return err
	}
	for _, name := range []string{shot, look} {
		if err := p.attach(ctx, name); err != nil {
			return err
		}
	}
	tag := fmt.Sprintf("Retake %s still %02d.", j.ID, i)
	count := images(tag) + ".length"
	// An earlier take of this still has the same tag and must not be taken for
	// the new one.
	before, err := p.number(ctx, count)
	if err != nil {
		return err
	}
	prompt := fmt.Sprintf("%s Using %s, edit the first image into a photorealistic photograph. Keep its camera position, lens, framing and every wall, door frame, window, column, stair, railing and piece of furniture exactly where it is, with the same outlines and widths; add nothing and remove nothing. Plain walls stay plain walls. %s Take only materials, colours and lighting from the second image. No text. Generate one 16:9 image.", tag, j.Flow.ImageModel, j.Stills[i].Note)
	if err := p.submit(ctx, prompt); err != nil {
		return err
	}
	for range 30 {
		if err := p.sleep(ctx, 8*time.Second); err != nil {
			return err
		}
		n, err := p.number(ctx, count)
		if err != nil {
			return err
		}
		if n <= before {
			continue
		}
		data, err := p.fetch(ctx, images(tag)+".pop()?.src")
		if err != nil {
			return err
		}
		raw := j.Styled(i) + ".raw"
		if err := os.WriteFile(raw, data, 0o644); err != nil {
			return err
		}
		defer os.Remove(raw)
		// A still is kept only once it is whole.
		part := j.Styled(i) + ".part.png"
		if err := ffmpeg("", "-i", raw, "-frames:v", "1", "-update", "1", part); err != nil {
			return err
		}
		return os.Rename(part, j.Styled(i))
	}
	return fmt.Errorf("Flow made no picture in 4 minutes")
}

// stop ends a clip run at once: going on could spend credits nobody agreed to.
type stop struct{ error }

// Clips generates each missing clip from its two stills. It approves only a
// quote of exactly the job's price, and no more than maxCredits in all.
func (r *Runner) Clips(ctx context.Context, maxCredits int) (out []Outcome, spent int, err error) {
	j := r.Job
	// One still per mark, as Stills checked against the preview.
	stills := len(j.Stills)
	if stills < 2 {
		return nil, 0, errors.New("\"stills\" lists fewer than two stills")
	}
	var files []string
	for i := range stills {
		if !Exists(j.Styled(i)) {
			return nil, 0, fmt.Errorf("still %02d is not made yet; run stills first", i)
		}
		files = append(files, j.Styled(i))
	}
	var names map[string]string
	failed := 0
	for i := range stills - 1 {
		switch {
		case Exists(j.Clip(i)):
			out = append(out, Outcome{Index: i, Result: "kept"})
			continue
		case Exists(j.Sent(i)):
			out = append(out, Outcome{Index: i, Result: "sent, not downloaded", Detail: "its credits were approved already: save it from the Flow project as " + j.Clip(i) + ", or delete " + j.Sent(i) + " to pay for it again"})
			continue
		}
		if spent+j.Flow.ClipCredits > maxCredits {
			return out, spent, fmt.Errorf("stopped before clip %02d: it would pass --max-credits %d", i, maxCredits)
		}
		if names == nil {
			if names, err = r.uploaded(ctx, files); err != nil {
				return out, spent, err
			}
		}
		approved, err := r.clip(ctx, i, names[j.Styled(i)], names[j.Styled(i+1)])
		if approved {
			spent += j.Flow.ClipCredits
		}
		if ctx.Err() != nil {
			return out, spent, ctx.Err()
		}
		if err != nil {
			shot := r.screenshot(ctx, fmt.Sprintf("fail-clip%02d.png", i))
			out = append(out, Outcome{Index: i, Result: "failed", Detail: err.Error() + " " + shot})
			r.note("clip %02d failed: %v", i, err)
			var halt stop
			if errors.As(err, &halt) {
				return out, spent, fmt.Errorf("clip %02d: %w", i, err)
			}
			if failed++; failed == giveUp {
				return out, spent, fmt.Errorf("stopped after %d clips failed in a row: %w", giveUp, err)
			}
			continue
		}
		failed = 0
		out = append(out, Outcome{Index: i, Result: "made"})
		r.note("clip %02d made", i)
	}
	return out, spent, nil
}

// clip reports whether it approved the clip's credits, whatever came after.
func (r *Runner) clip(ctx context.Context, i int, first, last string) (approved bool, err error) {
	j, p := r.Job, r.page()
	// The project is opened again: the last clip left the page in the editor.
	if err := p.do(ctx, "open", j.Flow.Project); err != nil {
		return false, err
	}
	if err := p.fresh(ctx); err != nil {
		return false, err
	}
	for _, name := range []string{first, last} {
		if err := p.attach(ctx, name); err != nil {
			return false, err
		}
	}
	videos, err := p.number(ctx, videoCount)
	if err != nil {
		return false, err
	}
	quotes, err := p.number(ctx, quoteCount)
	if err != nil {
		return false, err
	}
	prompt := fmt.Sprintf("Generate one %d second 16:9 720p video with %s, one output. %s is the first frame and %s is the last frame. One smooth continuous steady camera move at even speed from the first frame to the last. Keep the architecture exactly as in the two frames; add no doors, windows, walls, furniture or people. No cuts, no text, no music.", Step, j.Flow.VideoModel, first, last)
	if err := p.submit(ctx, prompt); err != nil {
		return false, err
	}
	quote := ""
	for range 20 {
		if err := p.sleep(ctx, 6*time.Second); err != nil {
			return false, err
		}
		n, err := p.number(ctx, quoteCount)
		if err != nil {
			return false, err
		}
		if n > quotes {
			if quote, err = p.eval(ctx, openQuote); err != nil {
				return false, err
			}
			if quote != "" {
				break
			}
		}
	}
	want := fmt.Sprintf("costing %d credits?", j.Flow.ClipCredits)
	switch {
	case quote == "":
		return false, stop{errors.New("Flow showed no price to approve; check that the project asks before it generates")}
	case len(quote) < len(want) || quote[:len(want)] != want:
		price, _, _ := cutLine(quote)
		return false, stop{fmt.Errorf("Flow asked %q, not the job's %d credits; nothing was approved", price, j.Flow.ClipCredits)}
	}
	// The marker is written before the click, so that a run cut off between the
	// two never pays twice.
	if err := os.WriteFile(j.Sent(i), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644); err != nil {
		return false, err
	}
	answer, err := p.eval(ctx, approveQuote)
	if err != nil {
		// The click may have landed: the marker stays.
		return true, stop{fmt.Errorf("approving failed and may have gone through: %w", err)}
	}
	if answer != "clicked" {
		return false, stop{errors.Join(errors.New("found no Approve button; nothing was approved"), os.Remove(j.Sent(i)))}
	}
	r.note("clip %02d approved for %d credits", i, j.Flow.ClipCredits)
	return true, r.download(ctx, i, videos)
}

func (r *Runner) download(ctx context.Context, i, videos int) error {
	j, p := r.Job, r.page()
	made := false
	for range 40 {
		if err := p.sleep(ctx, 8*time.Second); err != nil {
			return err
		}
		n, err := p.number(ctx, videoCount)
		if err != nil {
			return err
		}
		if made = n > videos; made {
			break
		}
	}
	if !made {
		return errors.New("Flow showed no new video in 5 minutes")
	}
	if err := p.sleep(ctx, 5*time.Second); err != nil {
		return err
	}
	if _, err := p.eval(ctx, `[...document.querySelectorAll('[aria-label="Open video in editor"]')].pop().click()`); err != nil {
		return err
	}
	const src = `[...document.querySelectorAll('video')].find(v=>v.currentSrc)?.currentSrc`
	for range 15 {
		if err := p.sleep(ctx, 6*time.Second); err != nil {
			return err
		}
		url, err := p.eval(ctx, src+`||''`)
		if err != nil {
			return err
		}
		if url != "" {
			break
		}
	}
	data, err := p.fetch(ctx, src)
	if err != nil {
		return err
	}
	part := j.Clip(i) + ".part.mp4"
	if err := os.WriteFile(part, data, 0o644); err != nil {
		return err
	}
	// An MP4 has "ftyp" here; an error page or a cut-off reply does not.
	if len(data) < 12 || string(data[4:8]) != "ftyp" {
		return errors.Join(errors.New("what the page gave is not an MP4"), os.Remove(part))
	}
	return os.Rename(part, j.Clip(i))
}

func cutLine(s string) (string, string, bool) {
	for i, c := range s {
		if c == '\n' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}
