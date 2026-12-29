// The intent under test is the walk's two picture steps: each still restyled
// from the preview's frame, and the clips joined to the preview's length,
// silent, with the room names. They run the real ffmpeg.
package flowwalk

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func needFFmpeg(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
}

// video encodes one colour after another, each for its seconds.
func video(t *testing.T, path string, parts ...string) {
	t.Helper()
	var args []string
	var inputs string
	for i := 0; i < len(parts); i += 2 {
		args = append(args, "-f", "lavfi", "-i", "color=c="+parts[i]+":s=320x180:r=24:d="+parts[i+1])
		inputs += "[" + strconv.Itoa(i/2) + ":v]"
	}
	args = append(args, "-filter_complex", inputs+"concat=n="+strconv.Itoa(len(parts)/2), "-pix_fmt", "yuv420p", "-c:v", "libx264", path)
	if err := ffmpeg("", args...); err != nil {
		t.Fatal(err)
	}
}

func frame(t *testing.T, path, at string) image.Image {
	t.Helper()
	out := filepath.Join(t.TempDir(), "f.png")
	if err := ffmpeg("", "-ss", at, "-i", path, "-frames:v", "1", "-update", "1", out); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// colourAt names the frame's colour away from where a room name goes.
func colourAt(t *testing.T, path, at string) string {
	t.Helper()
	r, g, b, _ := frame(t, path, at).At(1000, 200).RGBA()
	switch hi := func(v uint32) bool { return v > 0x8000 }; {
	case hi(r) && hi(g) && hi(b):
		return "white"
	case hi(r):
		return "red"
	case hi(b):
		return "blue"
	case g > 0x4000:
		return "green"
	}
	return "black"
}

// named reports whether a room name is drawn: white letters in the bottom left.
func named(t *testing.T, path, at string) bool {
	t.Helper()
	img := frame(t, path, at)
	white := 0
	for x := 40; x < 300; x++ {
		for y := 620; y < 690; y++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			if c.R > 200 && c.G > 200 && c.B > 200 {
				white++
			}
		}
	}
	return white > 100
}

func TestTheJoinedWalkIsThePreviewsLengthWithRoomNames(t *testing.T) {
	needFFmpeg(t)
	j := job(t, 4)
	video(t, j.Video, "black", "10")
	j.Rooms = []Room{{From: 2, Name: "Living room"}, {From: 6, Name: "Kitchen"}}
	// Flow's clips are all 4 s; the last part of a 10 s walk is 2 s.
	video(t, j.Clip(0), "red", "4")
	video(t, j.Clip(1), "green", "4")
	video(t, j.Clip(2), "blue", "2", "white", "2")
	if err := j.Join(); err != nil {
		t.Fatal(err)
	}
	if d, err := duration(j.Out); err != nil || d < 9.95 || d > 10.05 {
		t.Errorf("the walk is %.3f s: %v", d, err)
	}
	// The last clip is sped to fit, not cut: its second half is still in it.
	for at, want := range map[string]string{"3.8": "red", "4.2": "green", "8.2": "blue", "9.6": "white"} {
		if got := colourAt(t, j.Out, at); got != want {
			t.Errorf("at %s s the walk is %s, want %s", at, got, want)
		}
	}
	for at, want := range map[string]bool{"1": false, "3": true, "7": true} {
		if got := named(t, j.Out, at); got != want {
			t.Errorf("at %s s a room name shows: %v", at, got)
		}
	}
	probe, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_type,width,height", "-of", "csv=p=0", j.Out).Output()
	if err != nil || strings.TrimSpace(string(probe)) != "video,1280,720" {
		t.Errorf("streams %q: %v", probe, err)
	}
}

func TestARetakenStillWaitsForTheNewPicture(t *testing.T) {
	needFFmpeg(t)
	j := job(t, 2)
	video(t, j.Video, "black", "4")
	picture := func(c color.Color) string {
		img := image.NewRGBA(image.Rect(0, 0, 8, 8))
		for x := range 8 {
			for y := range 8 {
				img.Set(x, y, c)
			}
		}
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	old, fresh := picture(color.White), picture(color.Black)
	// Still 0 is kept; still 1 is taken again, with its first take still in Flow.
	if err := os.Remove(j.Styled(1)); err != nil {
		t.Fatal(err)
	}
	f := &fakeFlow{pictures: []string{old}, next: fresh}
	out, err := runner(j, f).Stills(context.Background())
	if err != nil || results(out) != "kept, made" || len(f.prompts) != 1 {
		t.Fatalf("outcomes %v, %d prompts, error %v", out, len(f.prompts), err)
	}
	b, err := os.ReadFile(j.Styled(1))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if r, _, _, _ := img.At(0, 0).RGBA(); r > 0x1000 {
		t.Error("the earlier take was kept as the new still")
	}
	// Flow shows no new picture: nothing is kept.
	if err := os.Remove(j.Styled(1)); err != nil {
		t.Fatal(err)
	}
	f.next = ""
	out, err = runner(j, f).Stills(context.Background())
	if err != nil || results(out) != "kept, failed" || Exists(j.Styled(1)) {
		t.Errorf("outcomes %v, error %v", out, err)
	}
}
