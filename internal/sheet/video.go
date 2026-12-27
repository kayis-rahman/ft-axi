package sheet

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// ParseTimes reads a comma-separated list of sample times, each in seconds or
// as [hours:]minutes:seconds.
func ParseTimes(list string) ([]float64, error) {
	var times []float64
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		parts := strings.Split(item, ":")
		total := 0.0
		for _, part := range parts {
			v, err := strconv.ParseFloat(part, 64)
			if err != nil || v < 0 || math.IsInf(v, 0) || math.IsNaN(v) || len(parts) > 3 {
				return nil, fmt.Errorf("sample time %q is not seconds or [hours:]minutes:seconds", item)
			}
			total = total*60 + v
		}
		times = append(times, total)
	}
	return times, nil
}

func clock(seconds float64) string {
	ms := int64(math.Round(seconds * 1000))
	return fmt.Sprintf("%d:%02d.%03d", ms/60000, ms/1000%60, ms%1000)
}

// Frames saves the video's frame at each time, at full size, into dir with
// ffmpeg and returns them as sources labelled with their times.
func Frames(video string, times []float64, dir string) ([]Source, error) {
	video, err := filepath.Abs(video)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(video); err != nil {
		return nil, err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	var sources []Source
	for i, t := range times {
		path := filepath.Join(dir, fmt.Sprintf("frame-%03d-%.3fs.png", i+1, t))
		// ffmpeg exits 0 and writes nothing for a time past the end, so an
		// earlier run's frame must not be left to pass for this one.
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		var stderr bytes.Buffer
		// -update 1 keeps ffmpeg from reading a % in the path as a numbering
		// pattern.
		cmd := exec.Command("ffmpeg", "-nostdin", "-loglevel", "error",
			"-ss", strconv.FormatFloat(t, 'f', 3, 64), "-i", video,
			"-frames:v", "1", "-update", "1", "-y", path)
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("ffmpeg at %s: %w: %s", clock(t), err, strings.TrimSpace(stderr.String()))
		}
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("%s has no frame at %s; is the time past its end?", video, clock(t))
		}
		sources = append(sources, Source{Path: path, Label: clock(t)})
	}
	return sources, nil
}
