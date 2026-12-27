// Package sheet puts pictures, or frames of a video, on one labelled contact
// sheet that an agent can read in a single picture read.
package sheet

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
	_ "golang.org/x/image/webp"
)

// Bounds of a sheet. Claude reads an image in 28x28 pixel patches and shrinks
// one past 1568 px on a side or 1568 patches on its standard tier
// (platform.claude.com/docs/en/build-with-claude/vision), which would blur the
// labels and the tiles, so a sheet stays inside both.
const (
	MaxEdge    = 1568
	PatchSide  = 28
	MaxPatches = 1568
)

// DefaultThreshold is the largest difference, on a 0-255 channel, between the
// means of the same block in two pictures that are still near-identical.
const DefaultThreshold = 6

const (
	// block is small so that a change of one character or icon moves a block
	// mean past the threshold, while video compression noise averages out.
	block = 8
	gap   = 8
	// minTile is the shortest a tile's long side may get before the sheet is
	// refused as unreadable.
	minTile = 200
	// smallCell lets pictures smaller than a label still get a readable one.
	smallCell = 240
)

var background = color.RGBA{0x30, 0x30, 0x30, 0xff}

// Source is one picture to place: the file to show and the label of its tile.
type Source struct {
	Path  string
	Label string
}

// Tile is a source's outcome. Number is the tile it is on; a dropped source
// carries the number of the tile it is near-identical to.
type Tile struct {
	Source
	Number  int
	Dropped bool
}

// Result describes a written sheet.
type Result struct {
	Width, Height int
	Tiles         []Tile
}

type picture struct {
	w, h  int // of the file, before shrinking
	img   image.Image
	means []uint8
}

// Write reads the sources, drops each one near-identical to an earlier tile and
// writes the rest to out, a .png or .jpg file. A negative threshold keeps all.
func Write(out string, sources []Source, threshold int) (Result, error) {
	var res Result
	encode, err := encoder(out)
	if err != nil {
		return res, err
	}
	if len(sources) == 0 {
		return res, errors.New("no pictures")
	}
	outInfo, outErr := os.Stat(out)
	var kept []picture
	var labels []string
	for _, s := range sources {
		if info, err := os.Stat(s.Path); err == nil && outErr == nil && os.SameFile(info, outInfo) {
			return res, fmt.Errorf("the sheet %s is also an input", out)
		}
		p, err := load(s.Path)
		if err != nil {
			return res, fmt.Errorf("%s: %w", s.Path, err)
		}
		if i := duplicateOf(p, kept, threshold); i >= 0 {
			res.Tiles = append(res.Tiles, Tile{Source: s, Number: i + 1, Dropped: true})
			continue
		}
		kept = append(kept, p)
		n := len(kept)
		res.Tiles = append(res.Tiles, Tile{Source: s, Number: n})
		labels = append(labels, s.Label)
		// Past this count no layout can reach minTile, so reading on only
		// costs memory.
		if n > (MaxEdge/minTile)*(MaxEdge/(minTile/4)) {
			return res, tooMany(n)
		}
	}
	l, err := plan(kept)
	if err != nil {
		return res, err
	}
	canvas := l.render(kept, labels)
	res.Width, res.Height = l.width, l.height

	tmp, err := os.CreateTemp(filepath.Dir(out), ".fm-sheet-*")
	if err != nil {
		return res, err
	}
	defer os.Remove(tmp.Name())
	err = tmp.Chmod(0o644)
	if err == nil {
		err = encode(tmp, canvas)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return res, err
	}
	return res, os.Rename(tmp.Name(), out)
}

func encoder(out string) (func(io.Writer, image.Image) error, error) {
	switch strings.ToLower(filepath.Ext(out)) {
	case ".png":
		return png.Encode, nil
	case ".jpg", ".jpeg":
		return func(w io.Writer, m image.Image) error {
			return jpeg.Encode(w, m, &jpeg.Options{Quality: 90})
		}, nil
	}
	return nil, fmt.Errorf("the sheet %q must end in .png or .jpg", out)
}

func load(path string) (picture, error) {
	f, err := os.Open(path)
	if err != nil {
		return picture{}, err
	}
	defer f.Close()
	src, _, err := image.Decode(f)
	if err != nil {
		return picture{}, err
	}
	b := src.Bounds()
	full := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(full, full.Bounds(), image.NewUniform(background), image.Point{}, draw.Src)
	draw.Draw(full, full.Bounds(), src, b.Min, draw.Over)
	p := picture{w: b.Dx(), h: b.Dy(), img: full, means: blockMeans(full)}
	// No tile is larger than the sheet, so nothing larger is held.
	if w, h := fit(p.w, p.h, MaxEdge, MaxEdge); w < p.w {
		p.img = scale(full, w, h)
	}
	return p, nil
}

func blockMeans(m *image.RGBA) []uint8 {
	w, h := m.Rect.Dx(), m.Rect.Dy()
	var means []uint8
	for y := 0; y < h; y += block {
		for x := 0; x < w; x += block {
			var sum [3]int
			n := 0
			for yy := y; yy < min(y+block, h); yy++ {
				for xx := x; xx < min(x+block, w); xx++ {
					i := m.PixOffset(xx, yy)
					for c := range sum {
						sum[c] += int(m.Pix[i+c])
					}
					n++
				}
			}
			for _, s := range sum {
				means = append(means, uint8(s/n))
			}
		}
	}
	return means
}

// duplicateOf returns the index of the first kept picture p is near-identical
// to, or -1.
func duplicateOf(p picture, kept []picture, threshold int) int {
next:
	for i, k := range kept {
		if k.w != p.w || k.h != p.h {
			continue
		}
		for j, v := range p.means {
			if d := int(v) - int(k.means[j]); d > threshold || -d > threshold {
				continue next
			}
		}
		return i
	}
	return -1
}

type layout struct {
	cols, cellW, cellH, labelH, width, height int
}

func tooMany(n int) error {
	return fmt.Errorf("%d different pictures do not fit on one readable sheet; pass fewer at a time", n)
}

// plan picks the column count that gives the largest tiles inside the bounds.
// Every cell has the middle picture's shape.
func plan(pics []picture) (layout, error) {
	n := len(pics)
	aspects := make([]float64, n)
	for i, p := range pics {
		aspects[i] = float64(p.w) / float64(p.h)
	}
	sort.Float64s(aspects)
	aspect := aspects[n/2]
	// A cell wider than this would hold every picture at its own size.
	native := smallCell
	for _, p := range pics {
		native = max(native, min(p.w, MaxEdge), min(int(float64(p.h)*aspect), MaxEdge))
	}
	var best layout
	const labelH = 30
	for cols := 1; cols <= n; cols++ {
		rows := (n + cols - 1) / cols
		for cellW := min(native, (MaxEdge-(cols+1)*gap)/cols); cellW > best.cellW; cellW-- {
			cellH := max(1, int(float64(cellW)/aspect+0.5))
			w := cols*cellW + (cols+1)*gap
			h := rows*(cellH+labelH) + (rows+1)*gap
			if w > MaxEdge || h > MaxEdge || patches(w)*patches(h) > MaxPatches {
				continue
			}
			if max(cellW, cellH) >= minTile {
				best = layout{cols, cellW, cellH, labelH, w, h}
			}
			break
		}
	}
	if best.cols == 0 {
		return best, tooMany(n)
	}
	return best, nil
}

func patches(px int) int { return (px + PatchSide - 1) / PatchSide }

// fit shrinks w x h to sit inside maxW x maxH, never enlarging it.
func fit(w, h, maxW, maxH int) (int, int) {
	if w <= maxW && h <= maxH {
		return w, h
	}
	if w*maxH >= h*maxW {
		return maxW, max(1, h*maxW/w)
	}
	return max(1, w*maxH/h), maxH
}

func scale(src image.Image, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), xdraw.Src, nil)
	return dst
}

func (l layout) render(pics []picture, labels []string) *image.RGBA {
	canvas := image.NewRGBA(image.Rect(0, 0, l.width, l.height))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(background), image.Point{}, draw.Src)
	for i, p := range pics {
		x := gap + (i%l.cols)*(l.cellW+gap)
		y := gap + (i/l.cols)*(l.cellH+l.labelH+gap)
		drawLabel(canvas, image.Rect(x, y, x+l.cellW, y+l.labelH), i+1, labels[i])
		w, h := fit(p.img.Bounds().Dx(), p.img.Bounds().Dy(), l.cellW, l.cellH)
		img := p.img
		if w != img.Bounds().Dx() || h != img.Bounds().Dy() {
			img = scale(img, w, h)
		}
		at := image.Pt(x+(l.cellW-w)/2, y+l.labelH+(l.cellH-h)/2)
		draw.Draw(canvas, image.Rectangle{at, at.Add(image.Pt(w, h))}, img, img.Bounds().Min, draw.Src)
	}
	return canvas
}

// drawLabel writes the tile number and name in white on black, at twice the
// font's size where that fits and else at its own.
func drawLabel(canvas *image.RGBA, r image.Rectangle, number int, name string) {
	face := basicfont.Face7x13
	prefix := fmt.Sprintf("%d ", number)
	zoom := 2
	if (len(prefix)+len([]rune(name)))*face.Advance*zoom > r.Dx() {
		zoom = 1
	}
	text := shorten(prefix, name, r.Dx()/(face.Advance*zoom))
	small := image.NewRGBA(image.Rect(0, 0, max(1, len([]rune(text))*face.Advance), face.Height))
	draw.Draw(small, small.Bounds(), image.Black, image.Point{}, draw.Src)
	(&font.Drawer{Dst: small, Src: image.White, Face: face, Dot: fixed.P(0, face.Ascent)}).DrawString(text)
	draw.Draw(canvas, r, image.Black, image.Point{}, draw.Src)
	dst := image.Rect(0, 0, small.Rect.Dx()*zoom, small.Rect.Dy()*zoom).Add(image.Pt(r.Min.X, r.Min.Y+(r.Dy()-face.Height*zoom)/2))
	xdraw.NearestNeighbor.Scale(canvas, dst.Intersect(r), small, image.Rect(0, 0, dst.Intersect(r).Dx()/zoom, small.Rect.Dy()), xdraw.Src, nil)
}

// shorten cuts the start of a name too long for max characters: file names in
// one set usually differ at their end.
func shorten(prefix, name string, maxChars int) string {
	runes := []rune(name)
	room := maxChars - len(prefix)
	if len(runes) <= room {
		return prefix + name
	}
	if room <= 2 {
		return strings.TrimSpace(prefix)
	}
	return prefix + ".." + string(runes[len(runes)-room+2:])
}
