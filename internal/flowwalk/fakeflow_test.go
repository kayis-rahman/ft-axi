package flowwalk

// fakeFlow stands in for agent-browser on a Flow project page. The snapshot
// lines, the price question and the quoted eval results are readings from the
// walk this job was ported from.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const snapshot = `- button "Add media menu" [expanded=false, ref=e97]
- menuitem "Upload" [expanded=false, ref=e163]
- textbox "Search assets" [ref=e141]
- button "Add to prompt" [ref=e185]
- textbox "What do you want to create?" [ref=e156]: 
- button "Add ingredients to the prompt box" [expanded=false, ref=e130]
`

// The start of an MP4 file, which is all the run reads of a download.
const mp4 = "\x00\x00\x00\x20ftypisom\x00\x00\x02\x00"

type fakeFlow struct {
	price int // what Flow asks for a clip; 0 asks nothing
	// noVideo leaves an approved clip unmade.
	noVideo bool
	// pictures are the data of each finished picture with the run's tag,
	// oldest first; the next submitted still adds next.
	pictures []string
	next     string

	prompts  []string
	uploads  []string
	approved int
	quotes   int
	videos   int
}

func quoted(s string) string {
	b, _ := json.Marshal(s)
	return string(b) + "\n"
}

func (f *fakeFlow) browser(_ context.Context, args ...string) (string, error) {
	switch args[0] {
	case "snapshot":
		return snapshot, nil
	case "fill":
		if args[1] == "@e156" {
			f.prompts = append(f.prompts, args[2])
		}
	case "upload":
		for _, file := range args[2:] {
			f.uploads = append(f.uploads, filepath.Base(file))
		}
	case "press":
		if args[1] != "Enter" {
			break
		}
		if strings.HasPrefix(f.prompts[len(f.prompts)-1], "Retake ") {
			if f.next != "" {
				f.pictures = append(f.pictures, f.next)
			}
		} else if f.price > 0 {
			f.quotes++
		}
	case "eval":
		return f.eval(args[1]), nil
	}
	return "✓ Done\n", nil
}

func (f *fakeFlow) eval(script string) string {
	switch {
	case script == videoCount:
		return fmt.Sprintln(f.videos)
	case script == quoteCount:
		return fmt.Sprintln(f.quotes)
	case script == openQuote:
		return quoted(fmt.Sprintf("costing %d credits?\n\ncheck\nApprove\ncheck\nAlways approve in project\nclose\nReject\nWhat do you want", f.price))
	case script == approveQuote:
		f.approved++
		if !f.noVideo {
			f.videos++
		}
		return quoted("clicked")
	case strings.Contains(script, "[role=option]"):
		return quoted("picked")
	case strings.HasSuffix(script, ".length"):
		return fmt.Sprintln(len(f.pictures))
	case strings.Contains(script, "readAsDataURL") && strings.Contains(script, "video"):
		return quoted(base64.StdEncoding.EncodeToString([]byte(mp4)))
	case strings.Contains(script, "readAsDataURL"):
		return quoted(base64.StdEncoding.EncodeToString([]byte(f.pictures[len(f.pictures)-1])))
	case strings.Contains(script, "currentSrc"):
		return quoted("blob:https://flow.google.com/3f2a")
	}
	return quoted("ok")
}

// job writes a job file of this many stills, whose stills are made already.
func job(t *testing.T, stills int) *Job {
	t.Helper()
	dir := t.TempDir()
	list := strings.TrimSuffix(strings.Repeat(`{"look":"look.jpg"},`, stills), ",")
	path := filepath.Join(dir, "walk.json")
	write(t, path, `{"video":"preview.mp4","out":"walk-out.mp4",
		"flow":{"profile":"work","project":"https://flow.google.com/project/p","image_model":"an image model","video_model":"a video model","clip_credits":12},
		"stills":[`+list+`]}`)
	write(t, filepath.Join(dir, "look.jpg"), "a look")
	j, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(j.Work, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range stills {
		write(t, j.Styled(i), fmt.Sprintf("still %d", i))
	}
	return j
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runner(j *Job, f *fakeFlow) *Runner {
	return &Runner{Job: j, Browser: f.browser, Sleep: func(ctx context.Context, _ time.Duration) error { return ctx.Err() }}
}

func results(out []Outcome) string {
	var r []string
	for _, o := range out {
		r = append(r, o.Result)
	}
	return strings.Join(r, ", ")
}
