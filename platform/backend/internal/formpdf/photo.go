package formpdf

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	_ "image/png" // photos and scans are also sent as PNG
	"math"
)

// A4 at 150 DPI, and its margin (apps.evidence.pages).
const (
	shortSide, longSide = 1240, 1754
	margin              = 40
	dpi                 = 150.0
	// maxPixels is the largest photo drawn: beyond a phone's largest camera.
	maxPixels = 120_000_000
	quality   = 75
)

// drawn is the photo as one upright A4 page: its JPEG and its size in pixels.
func drawn(body []byte) (page []byte, wide, high int, err error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil {
		return nil, 0, 0, broken("a photo: %w", err)
	}
	if config.Width < 1 || config.Height < 1 || config.Width > maxPixels/config.Height {
		return nil, 0, 0, broken("a photo of %d by %d", config.Width, config.Height)
	}
	photo, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, 0, 0, broken("a photo: %w", err)
	}
	turn := orientation(body)
	w, h := config.Width, config.Height
	if turn >= 5 {
		w, h = h, w
	}
	wide, high = shortSide, longSide
	if w > h {
		wide, high = longSide, shortSide
	}
	scale := math.Min(float64(wide-2*margin)/float64(w), float64(high-2*margin)/float64(h))
	fitW, fitH := max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
	small := image.Rect(0, 0, fitW, fitH)
	if turn >= 5 {
		small = image.Rect(0, 0, fitH, fitW)
	}
	fitted := resized(photo, small.Dx(), small.Dy())

	canvas := image.NewRGBA(image.Rect(0, 0, wide, high))
	draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
	left, top := (wide-fitW)/2, (high-fitH)/2
	for y := range fitH {
		for x := range fitW {
			sx, sy := upright(turn, x, y, fitW, fitH)
			canvas.SetRGBA(left+x, top+y, fitted.RGBAAt(sx, sy))
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, canvas, &jpeg.Options{Quality: quality}); err != nil {
		return nil, 0, 0, broken("drawing a photo: %w", err)
	}
	return out.Bytes(), wide, high, nil
}

// upright is where the pixel x, y of the upright photo (w by h) is in the
// photo as the camera wrote it, for each EXIF orientation.
func upright(turn, x, y, w, h int) (int, int) {
	switch turn {
	case 2:
		return w - 1 - x, y
	case 3:
		return w - 1 - x, h - 1 - y
	case 4:
		return x, h - 1 - y
	case 5:
		return y, x
	case 6:
		return y, w - 1 - x
	case 7:
		return h - 1 - y, w - 1 - x
	case 8:
		return h - 1 - y, x
	default:
		return x, y
	}
}

// share is what one source pixel gives a drawn pixel.
type share struct {
	at     int
	weight float32
}

// shares spreads from source pixels over to drawn ones with a triangle
// filter: an average when the photo shrinks, a blend when it grows.
func shares(from, to int) [][]share {
	ratio := float64(from) / float64(to)
	reach := math.Max(1, ratio)
	out := make([][]share, to)
	for i := range out {
		centre := (float64(i) + 0.5) * ratio
		var sum float32
		for at := max(0, int(centre-reach)); at < min(from, int(math.Ceil(centre+reach))); at++ {
			if w := float32(1 - math.Abs(float64(at)+0.5-centre)/reach); w > 0 {
				out[i] = append(out[i], share{at, w})
				sum += w
			}
		}
		for k := range out[i] {
			out[i][k].weight /= sum
		}
	}
	return out
}

// resized is the photo at w by h on white. It reads the photo a row at a
// time, so only the small picture is held beside the photo itself.
func resized(photo image.Image, w, h int) *image.RGBA {
	bounds := photo.Bounds()
	across, down := shares(bounds.Dx(), w), shares(bounds.Dy(), h)
	// giving[row] lists the drawn rows that source row adds to.
	giving := make([][]share, bounds.Dy())
	for y, list := range down {
		for _, s := range list {
			giving[s.at] = append(giving[s.at], share{y, s.weight})
		}
	}
	sums := make([]float32, w*h*3)
	row := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), 1))
	line := make([]float32, w*3)
	for y, to := range giving {
		if len(to) == 0 {
			continue
		}
		draw.Draw(row, row.Bounds(), image.White, image.Point{}, draw.Src)
		draw.Draw(row, row.Bounds(), photo, image.Pt(bounds.Min.X, bounds.Min.Y+y), draw.Over)
		for x, list := range across {
			var r, g, b float32
			for _, s := range list {
				px := row.Pix[s.at*4 : s.at*4+3 : s.at*4+3]
				r += float32(px[0]) * s.weight
				g += float32(px[1]) * s.weight
				b += float32(px[2]) * s.weight
			}
			line[x*3], line[x*3+1], line[x*3+2] = r, g, b
		}
		for _, s := range to {
			sum := sums[s.at*w*3 : (s.at+1)*w*3]
			for i, v := range line {
				sum[i] += v * s.weight
			}
		}
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range w * h {
		out.SetRGBA(i%w, i/w, color.RGBA{level(sums[i*3]), level(sums[i*3+1]), level(sums[i*3+2]), 255})
	}
	return out
}

func level(v float32) uint8 { return uint8(min(255, max(0, v+0.5))) }

// orientation is the EXIF orientation of a JPEG, or 1.
func orientation(body []byte) int {
	if len(body) < 4 || body[0] != 0xff || body[1] != 0xd8 {
		return 1
	}
	for at := 2; at+4 <= len(body) && body[at] == 0xff; {
		marker, size := body[at+1], int(binary.BigEndian.Uint16(body[at+2:]))
		if marker == 0xda || size < 2 || at+2+size > len(body) {
			return 1
		}
		segment := body[at+4 : at+2+size]
		if marker == 0xe1 && bytes.HasPrefix(segment, []byte("Exif\x00\x00")) {
			return exifOrientation(segment[6:])
		}
		at += 2 + size
	}
	return 1
}

func exifOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder = binary.BigEndian
	if string(tiff[:2]) == "II" {
		order = binary.LittleEndian
	}
	at := int(order.Uint32(tiff[4:]))
	if at < 8 || at+2 > len(tiff) {
		return 1
	}
	for i := range int(order.Uint16(tiff[at:])) {
		entry := at + 2 + i*12
		if entry+12 > len(tiff) {
			break
		}
		if order.Uint16(tiff[entry:]) == 0x0112 {
			if turn := int(order.Uint16(tiff[entry+8:])); turn >= 1 && turn <= 8 {
				return turn
			}
		}
	}
	return 1
}
