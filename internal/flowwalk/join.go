package flowwalk

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

const (
	width, height = 1280, 720
	fps           = 24
)

// label draws a room's name at the bottom left of a clear frame. It is drawn
// here because a stock ffmpeg may be built without drawtext.
func label(path, name string) error {
	parsed, err := opentype.Parse(goregular.TTF)
	if err != nil {
		return err
	}
	face, err := opentype.NewFace(parsed, &opentype.FaceOptions{Size: 40, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return err
	}
	defer face.Close()
	const margin, pad = 43, 15
	m := face.Metrics()
	d := &font.Drawer{Src: image.White, Face: face}
	wide := d.MeasureString(name).Ceil()
	box := image.Rect(margin-pad, height-margin-(m.Ascent+m.Descent).Ceil()-pad, margin+wide+pad, height-margin+pad)
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, box, image.NewUniform(color.RGBA{A: 128}), image.Point{}, draw.Src)
	d.Dst, d.Dot = img, fixed.P(margin, height-margin-m.Descent.Ceil())
	d.DrawString(name)
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Join writes the walk: each clip sped or slowed to fill its part of the
// preview, one after another, silent, with the room names.
func (j *Job) Join() error {
	marks, err := j.Marks()
	if err != nil {
		return err
	}
	clips := len(marks) - 1
	for i := range clips {
		if !Exists(j.Clip(i)) {
			return fmt.Errorf("clip %02d is not there yet; run clips first", i)
		}
	}
	dir := filepath.Join(j.Work, "join")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var list strings.Builder
	for i := range clips {
		have, err := duration(j.Clip(i))
		if err != nil {
			return err
		}
		want := marks[i+1] - marks[i]
		// Frames are counted from the walk's start, so that rounding never adds
		// up over the clips.
		frames := int(marks[i+1]*fps+0.5) - int(marks[i]*fps+0.5)
		part := fmt.Sprintf("part%02d.mp4", i)
		filter := fmt.Sprintf("setpts=PTS*%.6f,fps=%d,scale=%d:%d,tpad=stop_mode=clone:stop_duration=1", want/have, fps, width, height)
		if err := ffmpeg(dir, "-i", j.Clip(i), "-an", "-vf", filter, "-frames:v", fmt.Sprint(frames),
			"-c:v", "libx264", "-crf", "14", "-preset", "medium", "-pix_fmt", "yuv420p", part); err != nil {
			return err
		}
		fmt.Fprintf(&list, "file %s\n", part)
	}
	if err := os.WriteFile(filepath.Join(dir, "list.txt"), []byte(list.String()), 0o644); err != nil {
		return err
	}
	args := []string{"-f", "concat", "-safe", "0", "-i", "list.txt"}
	var filters []string
	last := "0:v"
	for n, room := range j.Rooms {
		name := fmt.Sprintf("label%02d.png", n)
		if err := label(filepath.Join(dir, name), room.Name); err != nil {
			return err
		}
		args = append(args, "-i", name)
		until := marks[clips]
		if n+1 < len(j.Rooms) {
			until = j.Rooms[n+1].From
		}
		out := fmt.Sprintf("v%d", n)
		filters = append(filters, fmt.Sprintf("[%s][%d:v]overlay=0:0:enable='gte(t,%g)*lt(t,%g)'[%s]", last, n+1, room.From, until, out))
		last = out
	}
	if len(filters) > 0 {
		args = append(args, "-filter_complex", strings.Join(filters, ";"), "-map", "["+last+"]")
	}
	if err := os.MkdirAll(filepath.Dir(j.Out), 0o755); err != nil {
		return err
	}
	// A failed encode must not leave a broken walk under the finished name.
	part := j.Out + ".part.mp4"
	args = append(args, "-an", "-c:v", "libx264", "-crf", "22", "-preset", "medium", "-pix_fmt", "yuv420p", "-movflags", "+faststart", part)
	if err := ffmpeg(dir, args...); err != nil {
		os.Remove(part)
		return err
	}
	return os.Rename(part, j.Out)
}
