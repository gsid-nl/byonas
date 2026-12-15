//go:build linux || windows

package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"

	"github.com/gsid-nl/byonas/internal/agent"
)

// The tray icon is drawn here, so there are no image files to ship: a NAS
// (a rounded box with two drive bays) in the colour of the status.

var levelColors = map[agent.Level]color.NRGBA{
	agent.LevelOK:    {22, 163, 74, 255},   // green
	agent.LevelBusy:  {37, 99, 235, 255},   // blue
	agent.LevelAway:  {113, 113, 122, 255}, // grey
	agent.LevelWarn:  {217, 119, 6, 255},   // amber
	agent.LevelError: {220, 38, 38, 255},   // red
}

// iconPNG is the icon for level, size pixels square.
func iconPNG(level agent.Level, size int) []byte {
	const ss = 4 // drawn 4 times as big, then scaled down: smooth edges
	n := size * ss
	big := make([]color.NRGBA, n*n)
	fg := levelColors[level]
	white := color.NRGBA{255, 255, 255, 255}
	box := rect{0.06, 0.12, 0.94, 0.88, 0.16}
	bays := []rect{{0.2, 0.28, 0.8, 0.44, 0.05}, {0.2, 0.56, 0.8, 0.72, 0.05}}
	for y := range n {
		for x := range n {
			fx, fy := (float64(x)+0.5)/float64(n), (float64(y)+0.5)/float64(n)
			switch {
			case !box.in(fx, fy):
				continue
			case (bays[0].in(fx, fy) || bays[1].in(fx, fy)) && !led(fx, fy):
				big[y*n+x] = white
			default:
				big[y*n+x] = fg
			}
		}
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			var r, g, b, a int
			for dy := range ss {
				for dx := range ss {
					c := big[(y*ss+dy)*n+x*ss+dx]
					r += int(c.R) * int(c.A)
					g += int(c.G) * int(c.A)
					b += int(c.B) * int(c.A)
					a += int(c.A)
				}
			}
			if a > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(r / a), uint8(g / a), uint8(b / a), uint8(a / (ss * ss))})
			}
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}

// led: the light at the right of each bay, in the colour of the box.
func led(x, y float64) bool {
	for _, cy := range []float64{0.36, 0.64} {
		if dx, dy := x-0.7, y-cy; dx*dx+dy*dy < 0.045*0.045 {
			return true
		}
	}
	return false
}

// rect is a rectangle with rounded corners, in fractions of the icon.
type rect struct{ x0, y0, x1, y1, r float64 }

func (q rect) in(x, y float64) bool {
	if x < q.x0 || x > q.x1 || y < q.y0 || y > q.y1 {
		return false
	}
	cx := min(max(x, q.x0+q.r), q.x1-q.r)
	cy := min(max(y, q.y0+q.r), q.y1-q.r)
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= q.r*q.r
}

// icoFile wraps PNG images in an .ico file, which Windows wants for a tray
// icon (it reads PNG in .ico since Vista).
func icoFile(sizes ...int) func(agent.Level) []byte {
	return func(level agent.Level) []byte {
		var head, data bytes.Buffer
		binary.Write(&head, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
		offset := 6 + 16*len(sizes)
		for _, s := range sizes {
			p := iconPNG(level, s)
			binary.Write(&head, binary.LittleEndian, struct {
				W, H, Colors, Reserved uint8
				Planes, Bits           uint16
				Size, Offset           uint32
			}{uint8(s), uint8(s), 0, 0, 1, 32, uint32(len(p)), uint32(offset + data.Len())})
			data.Write(p)
		}
		head.Write(data.Bytes())
		return head.Bytes()
	}
}
