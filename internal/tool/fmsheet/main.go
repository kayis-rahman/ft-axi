// Package fmsheet is fm-sheet, which writes one labelled contact sheet from pictures, or from a
// video's frames at given times, so that they cost one picture read.
package fmsheet

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/sheet"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// Spec is the tool's command table.
var Spec = axi.Tool{
	Old:         "fm-sheet",
	Description: "Put pictures, or a video's frames at given times, on one labelled contact sheet that costs one picture read.",
	Commands: []*axi.Command{
		{Args: "[picture...]", Max: -1,
			Summary: "write one labelled contact sheet (.png or .jpg) and list each tile's full-size file",
			Flags: []axi.Flag{
				{Name: "out", Value: "<sheet.png>", Def: "", Help: "the sheet to write (required)"},
				{Name: "video", Value: "<clip>", Def: "", Help: "take frames from a video; needs -at and ffmpeg, and no pictures"},
				{Name: "at", Value: "<times>", Def: "", Help: "times in seconds or [hours:]minutes:seconds, comma separated"},
				{Name: "threshold", Value: "<n>", Def: sheet.DefaultThreshold, Help: "drop a picture near-identical to an earlier tile; -1 keeps all"},
			},
			Examples: []string{"{} -out /tmp/s.png a.png b.png", "{} -out /tmp/s.png -video clip.mp4 -at 0,2.5,1:05"}},
	},
	Notes: `The sheet is at most 1568 px a side and 1568 image patches of 28 px, so it is read without being
shrunk. PNG, JPEG, WebP and GIF pictures are read. Frames are saved at full size in SHEET-frames/
beside the sheet. A picture near-identical to an earlier tile has the same size, and no 8x8 block's
mean colour differs by more than -threshold (0-255).

Each row of pictures is a tile number, its label, whether it was dropped as near-identical to that
tile, and the full-size file to open when a tile is too small to judge.
`,
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	os.Exit(command(args, os.Stdout))
}

func command(args []string, stdout io.Writer) int {
	call, code, done := Spec.Parse(args, stdout)
	if done {
		return code
	}
	if err := run(call, stdout); err != nil {
		return axi.Fail(stdout, err)
	}
	return 0
}

func run(call *axi.Call, stdout io.Writer) error {
	out, video, at := call.String("out"), call.String("video"), call.String("at")
	if out == "" {
		return axi.Usagef("-out is required").With("Run `" + Spec.Name() + " -out <sheet.png> <picture>...`")
	}
	switch strings.ToLower(filepath.Ext(out)) {
	case ".png", ".jpg", ".jpeg":
	default:
		return axi.Usagef("the sheet %q must end in .png or .jpg", out)
	}
	isVideo := video != "" || at != ""
	var times []float64
	switch {
	case isVideo && (video == "" || at == "" || len(call.Args) > 0):
		return axi.Usagef("a video takes both -video and -at, and no pictures")
	case isVideo:
		var err error
		if times, err = sheet.ParseTimes(at); err != nil {
			return axi.Usagef("%s", err)
		}
	case len(call.Args) == 0:
		return axi.Usagef("no pictures").With("Run `" + Spec.Name() + " -out <sheet.png> <picture>...`")
	}
	outPath, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	var sources []sheet.Source
	if isVideo {
		sources, err = sheet.Frames(video, times, strings.TrimSuffix(outPath, filepath.Ext(outPath))+"-frames")
		if err != nil {
			return err
		}
	} else {
		for _, arg := range call.Args {
			path, err := filepath.Abs(arg)
			if err != nil {
				return err
			}
			sources = append(sources, sheet.Source{Path: path, Label: filepath.Base(path)})
		}
	}
	res, err := sheet.Write(outPath, sources, call.Int("threshold"))
	if err != nil {
		return err
	}
	kept := 0
	var rows [][]any
	for _, t := range res.Tiles {
		if !t.Dropped {
			kept++
		}
		rows = append(rows, []any{t.Number, t.Label, t.Dropped, t.Path})
	}
	var d toon.Doc
	d.Field("sheet", outPath)
	d.Field("size", fmt.Sprintf("%dx%d", res.Width, res.Height))
	d.Field("tiles", fmt.Sprintf("%d of %d pictures", kept, len(rows)))
	d.Table("pictures", "none", []string{"tile", "label", "dropped", "path"}, rows)
	fmt.Fprint(stdout, d.String())
	return nil
}
