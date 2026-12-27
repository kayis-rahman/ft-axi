package fmsheet

// Intent, from the request for fm-sheet: from pictures, or a video with sample
// times, write one labelled contact sheet of bounded size, drop near-identical
// frames and print each tile's full-size path.
//
// testdata holds renderings of this repository's chat page
// (internal/colabgpu/web.html): chat.png as it is, mark.png with one "?" added
// to the input's hint, stopped.png with its Start button shown.

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// sheetOf runs the command and returns what it printed, without the first
// line, and the sheet it wrote.
// header counts the lines before the first tile: sheet, size, tiles and the
// table's own.
const header = 4

// runSheet is the command, with a refusal as an error that holds what it printed.
func runSheet(args []string, out *bytes.Buffer) error {
	if command(args, out) != 0 {
		return errors.New(out.String())
	}
	return nil
}

func sheetOf(t *testing.T, args ...string) (lines []string, img image.Image) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "sheet.png")
	var printed bytes.Buffer
	if err := runSheet(append([]string{"-out", out}, args...), &printed); err != nil {
		t.Fatal(err)
	}
	img = readPNG(t, out)
	lines = strings.Split(strings.TrimSuffix(printed.String(), "\n"), "\n")
	b := img.Bounds()
	if want := "sheet: " + out + "\nsize: " + itoa(b.Dx()) + "x" + itoa(b.Dy()); strings.Join(lines[:2], "\n") != want {
		t.Errorf("first lines %q, want %q", lines[:2], want)
	}
	// The documented limits past which Claude shrinks a picture.
	if b.Dx() > 1568 || b.Dy() > 1568 || ((b.Dx()+27)/28)*((b.Dy()+27)/28) > 1568 {
		t.Errorf("sheet is %dx%d, past the limits", b.Dx(), b.Dy())
	}
	return lines[header:], img
}

func itoa(n int) string { return strconv.Itoa(n) }

func readPNG(t *testing.T, path string) image.Image {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func wantLines(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("printed:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestPicturesDropRepeatsAndKeepASmallChange(t *testing.T) {
	chat, mark, stopped := fixture(t, "chat.png"), fixture(t, "mark.png"), fixture(t, "stopped.png")
	lines, _ := sheetOf(t, chat, chat, mark, stopped, mark)
	wantLines(t, lines,
		"  1,chat.png,false,"+chat,
		"  1,chat.png,true,"+chat,
		"  2,mark.png,false,"+mark,
		"  3,stopped.png,false,"+stopped,
		"  2,mark.png,true,"+mark,
	)
}

func TestNegativeThresholdKeepsEveryPicture(t *testing.T) {
	chat := fixture(t, "chat.png")
	lines, _ := sheetOf(t, "-threshold", "-1", chat, chat)
	wantLines(t, lines, "  1,chat.png,false,"+chat, "  2,chat.png,false,"+chat)
}

func TestEachTileHasItsOwnLabel(t *testing.T) {
	chat := fixture(t, "chat.png")
	_, img := sheetOf(t, "-threshold", "-1", chat, chat)
	// Both tiles hold the same picture, so only their labels can differ: the
	// left and right halves must match below the label bar and not inside it.
	half := img.Bounds().Dx() / 2
	differsAbove, differsBelow := false, false
	for y := 0; y < img.Bounds().Dy(); y++ {
		for x := 0; x < half-8; x++ {
			if img.At(x, y) != img.At(x+half-4, y) {
				if y < 8+30 {
					differsAbove = true
				} else {
					differsBelow = true
				}
			}
		}
	}
	if !differsAbove || differsBelow {
		t.Errorf("labels differ: %v, pictures differ: %v; want true, false", differsAbove, differsBelow)
	}
}

func TestManyLargePicturesStayInBounds(t *testing.T) {
	args := []string{"-threshold", "-1"}
	for range 12 {
		args = append(args, fixture(t, "chat.png"))
	}
	lines, _ := sheetOf(t, args...)
	if len(lines) != 12 {
		t.Errorf("%d pictures listed, want 12", len(lines))
	}
}

func TestMorePicturesThanStayReadableAreRefused(t *testing.T) {
	out := filepath.Join(t.TempDir(), "sheet.png")
	args := []string{"-out", out, "-threshold", "-1"}
	for range 80 {
		args = append(args, fixture(t, "chat.png"))
	}
	err := runSheet(args, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "pass fewer") {
		t.Errorf("error %v, want one asking for fewer pictures", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a sheet was written")
	}
}

func TestSheetNeverOverwritesAnInput(t *testing.T) {
	data, err := os.ReadFile(fixture(t, "chat.png"))
	if err != nil {
		t.Fatal(err)
	}
	in := filepath.Join(t.TempDir(), "chat.png")
	if err := os.WriteFile(in, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runSheet([]string{"-out", in, in}, &bytes.Buffer{}); err == nil {
		t.Error("no error")
	}
	if after, _ := os.ReadFile(in); !bytes.Equal(after, data) {
		t.Error("the input changed")
	}
}

// clip encodes a video showing each picture for one second, in H.264 as screen
// recordings are.
func clip(t *testing.T, pictures ...string) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	var args []string
	var inputs string
	for i, p := range pictures {
		args = append(args, "-loop", "1", "-framerate", "10", "-t", "1", "-i", p)
		inputs += "[" + itoa(i) + ":v]"
	}
	// The % checks that a path is never read as a frame numbering pattern.
	path := filepath.Join(t.TempDir(), "clip 100%d.mp4")
	args = append(args, "-filter_complex", inputs+"concat=n="+itoa(len(pictures))+",format=yuv420p",
		"-c:v", "libx264", "-f", "mp4", path)
	if out, err := exec.Command("ffmpeg", append([]string{"-loglevel", "error"}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	return path
}

func TestVideoSamplesAreLabelledByTimeAndSaved(t *testing.T) {
	video := clip(t, fixture(t, "chat.png"), fixture(t, "mark.png"), fixture(t, "stopped.png"))
	out := filepath.Join(t.TempDir(), "take 100%.png")
	var printed bytes.Buffer
	if err := runSheet([]string{"-out", out, "-video", video, "-at", "0.2,0.7,1.5,0:02.5"}, &printed); err != nil {
		t.Fatal(err)
	}
	frames := strings.TrimSuffix(out, ".png") + "-frames"
	want := []string{
		`  1,"0:00.200",false,` + filepath.Join(frames, "frame-001-0.200s.png"),
		`  1,"0:00.700",true,` + filepath.Join(frames, "frame-002-0.700s.png"),
		`  2,"0:01.500",false,` + filepath.Join(frames, "frame-003-1.500s.png"),
		`  3,"0:02.500",false,` + filepath.Join(frames, "frame-004-2.500s.png"),
	}
	lines := strings.Split(strings.TrimSuffix(printed.String(), "\n"), "\n")
	wantLines(t, lines[header:], want...)
	// The printed file is the frame at the video's own size.
	source := readPNG(t, fixture(t, "chat.png")).Bounds()
	if got := readPNG(t, filepath.Join(frames, "frame-001-0.200s.png")).Bounds(); got != source {
		t.Errorf("saved frame is %v, want %v", got, source)
	}
}

func TestSampleTimePastTheEndFails(t *testing.T) {
	video := clip(t, fixture(t, "chat.png"))
	out := filepath.Join(t.TempDir(), "sheet.png")
	err := runSheet([]string{"-out", out, "-video", video, "-at", "30"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "no frame at 0:30.000") {
		t.Errorf("error %v, want no frame at 0:30.000", err)
	}
}
