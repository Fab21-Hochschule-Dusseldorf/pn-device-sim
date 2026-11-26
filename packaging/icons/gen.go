//go:build ignore

// gen draws the app's icons (our own drawing: a rack of a head module and three I/O modules
// with LEDs) into this folder: tray.png (a black template for the macOS menu bar), tray.ico
// (Windows' notification area), app.ico (Windows) and app.iconset (for iconutil: macOS).
//
//	go run packaging/icons/gen.go && iconutil -c icns packaging/icons/app.iconset
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"
)

type shape struct {
	x0, y0, x1, y1, r float64 // a rounded rectangle, or a circle when x1 == 0 (center x0, y0)
	c                 color.NRGBA
	cut               bool // erases instead of painting
}

func (s shape) in(x, y float64) bool {
	if s.x1 == 0 {
		return math.Hypot(x-s.x0, y-s.y0) <= s.r
	}
	if x < s.x0 || x > s.x1 || y < s.y0 || y > s.y1 {
		return false
	}
	cx := math.Max(s.x0+s.r, math.Min(x, s.x1-s.r))
	cy := math.Max(s.y0+s.r, math.Min(y, s.y1-s.r))
	return math.Hypot(x-cx, y-cy) <= s.r
}

func rect(x0, y0, x1, y1, r float64, c color.NRGBA) shape { return shape{x0, y0, x1, y1, r, c, false} }
func dot(x, y, r float64, c color.NRGBA) shape            { return shape{x0: x, y0: y, r: r, c: c} }

var (
	white  = color.NRGBA{255, 255, 255, 255}
	black  = color.NRGBA{0, 0, 0, 255}
	blue   = color.NRGBA{37, 99, 235, 255}
	green  = color.NRGBA{34, 197, 94, 255}
	orange = color.NRGBA{245, 158, 11, 255}
)

// rack is the drawing in unit coordinates: fg for the modules, led for their LEDs (cut: holes).
func rack(fg, led1, led2 color.NRGBA, holes bool) []shape {
	s := []shape{
		rect(0.10, 0.80, 0.90, 0.86, 0.02, fg), // the rail
		rect(0.12, 0.14, 0.36, 0.78, 0.04, fg), // the head module
	}
	leds := []shape{dot(0.24, 0.26, 0.05, led1), dot(0.24, 0.42, 0.05, led2)}
	for i, x := range []float64{0.42, 0.59, 0.76} {
		s = append(s, rect(x, 0.24, x+0.14, 0.78, 0.03, fg))
		c := led1
		if i == 1 {
			c = led2
		}
		leds = append(leds, dot(x+0.07, 0.35, 0.04, c), dot(x+0.07, 0.50, 0.04, led1))
	}
	if holes {
		for i := range leds {
			leds[i].cut = true
		}
	}
	return append(s, leds...)
}

func draw(size int, shapes []shape) *image.NRGBA {
	const ss = 4 // samples per pixel and axis
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var r, g, b, a float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					x := (float64(px) + (float64(sx)+0.5)/ss) / float64(size)
					y := (float64(py) + (float64(sy)+0.5)/ss) / float64(size)
					var c color.NRGBA
					for _, s := range shapes {
						if s.in(x, y) {
							if s.cut {
								c = color.NRGBA{}
							} else {
								c = s.c
							}
						}
					}
					al := float64(c.A) / 255
					r, g, b, a = r+float64(c.R)*al, g+float64(c.G)*al, b+float64(c.B)*al, a+al
				}
			}
			if a > 0 {
				img.SetNRGBA(px, py, color.NRGBA{uint8(r / a), uint8(g / a), uint8(b / a), uint8(255 * a / ss / ss)})
			}
		}
	}
	return img
}

func pngOf(img image.Image) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		log.Fatal(err)
	}
	return b.Bytes()
}

// ico packs PNG images into an icon file (PNG entries: Windows Vista and later).
func ico(pngs map[int][]byte, sizes ...int) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
	off := 6 + 16*len(sizes)
	for _, s := range sizes {
		d := uint8(s)
		if s >= 256 {
			d = 0
		}
		binary.Write(&b, binary.LittleEndian, struct {
			W, H, Colors, Reserved uint8
			Planes, BPP            uint16
			Size, Offset           uint32
		}{d, d, 0, 0, 1, 32, uint32(len(pngs[s])), uint32(off)})
		off += len(pngs[s])
	}
	for _, s := range sizes {
		b.Write(pngs[s])
	}
	return b.Bytes()
}

func write(name string, data []byte) {
	if err := os.WriteFile(filepath.Join("packaging", "icons", name), data, 0o644); err != nil {
		log.Fatal(err)
	}
}

func main() {
	template := rack(black, black, black, true)
	tray := rack(blue, green, orange, false)
	app := append([]shape{rect(0.03, 0.03, 0.97, 0.97, 0.22, blue)}, func() []shape {
		var s []shape
		for _, sh := range rack(white, green, orange, false) { // (the rack, a little smaller, on the tile)
			if sh.x1 == 0 {
				sh.x0, sh.y0, sh.r = 0.5+(sh.x0-0.5)*0.72, 0.5+(sh.y0-0.5)*0.72, sh.r*0.72
			} else {
				sh.x0, sh.x1 = 0.5+(sh.x0-0.5)*0.72, 0.5+(sh.x1-0.5)*0.72
				sh.y0, sh.y1, sh.r = 0.5+(sh.y0-0.5)*0.72, 0.5+(sh.y1-0.5)*0.72, sh.r*0.72
			}
			s = append(s, sh)
		}
		return s
	}()...)

	write("tray.png", pngOf(draw(32, template)))
	trays := map[int][]byte{16: pngOf(draw(16, tray)), 32: pngOf(draw(32, tray))}
	write("tray.ico", ico(trays, 16, 32))
	apps := map[int][]byte{}
	for _, s := range []int{16, 32, 48, 64, 128, 256, 512, 1024} {
		apps[s] = pngOf(draw(s, app))
	}
	write("app.ico", ico(apps, 16, 32, 48, 256))
	write("app.png", apps[1024])
	set := filepath.Join("packaging", "icons", "app.iconset")
	os.MkdirAll(set, 0o755)
	for _, e := range []struct {
		name string
		size int
	}{{"16x16", 16}, {"16x16@2x", 32}, {"32x32", 32}, {"32x32@2x", 64}, {"128x128", 128}, {"128x128@2x", 256}, {"256x256", 256}, {"256x256@2x", 512}, {"512x512", 512}, {"512x512@2x", 1024}} {
		os.WriteFile(filepath.Join(set, "icon_"+e.name+".png"), apps[e.size], 0o644)
	}
}
