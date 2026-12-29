// Package flowwalk turns a preview video of a walk into a Google Flow one: a
// restyled still every few seconds, a generated clip from each still to the
// next, and the clips joined to the preview's length with a name per room.
package flowwalk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Step is the seconds of the preview one clip covers, and the length asked of
// Flow for it.
const Step = 4

// Job is one walk, as its job file says it. Everything that differs from one
// house or account to another is here, never in the program.
type Job struct {
	Video  string  `json:"video"`
	Out    string  `json:"out"`
	Flow   Flow    `json:"flow"`
	Stills []Still `json:"stills,omitempty"`
	Rooms  []Room  `json:"rooms,omitempty"`

	// ID keeps this job's files apart from other jobs' in one Flow project.
	ID string `json:"-"`
	// Work holds the stills, clips and markers, so a run can be resumed.
	Work string `json:"-"`
}

// Flow says where and with what the pictures are made.
type Flow struct {
	Profile    string `json:"profile"`
	Project    string `json:"project"`
	ImageModel string `json:"image_model"`
	VideoModel string `json:"video_model"`
	// ClipCredits is the only price a clip is approved at.
	ClipCredits int `json:"clip_credits"`
}

// Still is what one still is restyled from.
type Still struct {
	Look string `json:"look"`
	Note string `json:"note,omitempty"`
}

// Room is a name shown from a time until the next room's.
type Room struct {
	From float64 `json:"from"`
	Name string  `json:"name"`
}

var unsafe = regexp.MustCompile(`[^a-z0-9]+`)

// Load reads a job file. Its paths are relative to its own folder.
func Load(path string) (*Job, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	j := &Job{}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(j); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, f := range []struct{ key, value string }{
		{"video", j.Video}, {"out", j.Out}, {"flow.profile", j.Flow.Profile}, {"flow.project", j.Flow.Project},
		{"flow.image_model", j.Flow.ImageModel}, {"flow.video_model", j.Flow.VideoModel},
	} {
		if f.value == "" {
			return nil, fmt.Errorf("%s: %q is required", path, f.key)
		}
	}
	if j.Flow.ClipCredits < 1 {
		return nil, fmt.Errorf("%s: \"flow.clip_credits\" is the credits one clip costs, at least 1", path)
	}
	for i, r := range j.Rooms {
		if r.Name == "" || r.From < 0 || i > 0 && r.From <= j.Rooms[i-1].From {
			return nil, fmt.Errorf("%s: rooms need a name and a \"from\" time later than the one before", path)
		}
	}
	dir := filepath.Dir(path)
	abs := func(p *string) {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(dir, *p)
		}
	}
	abs(&j.Video)
	abs(&j.Out)
	for i := range j.Stills {
		abs(&j.Stills[i].Look)
	}
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	j.ID = strings.Trim(unsafe.ReplaceAllString(strings.ToLower(stem), "-"), "-")
	if j.ID == "" {
		j.ID = "walk"
	}
	j.Work = filepath.Join(dir, stem+".work")
	return j, nil
}

// Marks are the preview's times of the stills, and last its end: clip n runs
// from mark n to mark n+1. The last clip covers what is left, from a quarter of
// a step to one and a quarter, so that none is squeezed into a few frames.
func Marks(duration float64) []float64 {
	clips := max(1, int(math.Ceil(duration/Step-0.25)))
	marks := make([]float64, clips+1)
	for i := range clips {
		marks[i] = float64(i * Step)
	}
	marks[clips] = duration
	return marks
}

// Marks reads the preview's length and returns its marks.
func (j *Job) Marks() ([]float64, error) {
	d, err := duration(j.Video)
	if err != nil {
		return nil, err
	}
	return Marks(d), nil
}

func (j *Job) checkStills(marks []float64) error {
	if len(j.Stills) != len(marks) {
		return fmt.Errorf("\"stills\" needs %d entries for this video, one per still; it has %d", len(marks), len(j.Stills))
	}
	for i, s := range j.Stills {
		if _, err := os.Stat(s.Look); err != nil {
			return fmt.Errorf("stills[%d].look: %w", i, err)
		}
	}
	return nil
}

// Shot is the preview's own frame at a mark, Styled its restyled picture and
// Clip the video from that still to the next.
func (j *Job) Shot(i int) string   { return filepath.Join(j.Work, fmt.Sprintf("shot%02d.png", i)) }
func (j *Job) Styled(i int) string { return filepath.Join(j.Work, fmt.Sprintf("still%02d.png", i)) }
func (j *Job) Clip(i int) string   { return filepath.Join(j.Work, fmt.Sprintf("clip%02d.mp4", i)) }

// Sent marks a clip whose credits were approved, so that it is never paid for
// twice.
func (j *Job) Sent(i int) string { return filepath.Join(j.Work, fmt.Sprintf("clip%02d.sent", i)) }

// Exists reports whether a file is there and not empty.
func Exists(path string) bool {
	s, err := os.Stat(path)
	return err == nil && s.Size() > 0
}

func ffmpeg(dir string, args ...string) error {
	var stderr bytes.Buffer
	cmd := exec.Command("ffmpeg", append([]string{"-nostdin", "-loglevel", "error", "-y"}, args...)...)
	cmd.Dir, cmd.Stderr = dir, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func duration(video string) (float64, error) {
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", video).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return 0, fmt.Errorf("ffprobe %s: %s", video, strings.TrimSpace(string(exit.Stderr)))
		}
		return 0, err
	}
	d, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s has no length that ffprobe can read", video)
	}
	return d, nil
}
