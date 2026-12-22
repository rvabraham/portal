package viewer

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"strings"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

const (
	// kittyClearSeq clears all visible Kitty graphics placements without error replies.
	kittyClearSeq = "\x1b_Ga=d,d=A,q=2\x1b\\"

	kittyChunkSize = 4096
	kittyMaxPxW    = 1920
	kittyMaxPxH    = 1080
)

// decodeImageOriented decodes PNG, JPEG, GIF, WebP, BMP, or TIFF bytes and
// applies EXIF Orientation (tags 1..8) before returning the pixel buffer so
// reported dimensions and rendered pixels match the image's upright orientation.
func decodeImageOriented(data []byte) (image.Image, string, error) {
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	if format == "jpeg" || format == "tiff" {
		if orient := parseEXIFOrientation(data); orient > 1 && orient <= 8 {
			img = applyEXIFOrientation(img, orient)
		}
	}
	return img, format, nil
}

// parseEXIFOrientation reads EXIF IFD0 tag 0x0112 (Orientation) from raw JPEG
// (via APP1 "Exif\x00\x00" segment) or TIFF bytes. Returns 1 when absent/invalid.
func parseEXIFOrientation(data []byte) int {
	if len(data) < 8 {
		return 1
	}
	// Direct TIFF header ("II" or "MM").
	if (data[0] == 'I' && data[1] == 'I') || (data[0] == 'M' && data[1] == 'M') {
		return parseTIFFOrientation(data)
	}
	// JPEG SOI (FF D8).
	if data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	off := 2
	for off+4 <= len(data) {
		if data[off] != 0xff {
			return 1
		}
		// Skip fill bytes (0xFF).
		for off < len(data) && data[off] == 0xff {
			off++
		}
		if off >= len(data) {
			return 1
		}
		marker := data[off]
		off++
		// SOS / EOI mark end of metadata headers.
		if marker == 0xda || marker == 0xd9 {
			return 1
		}
		// Standalone markers without length.
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd7) {
			continue
		}
		if off+2 > len(data) {
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(data[off : off+2]))
		off += 2
		if segLen < 2 || off+segLen-2 > len(data) {
			return 1
		}
		payload := data[off : off+segLen-2]
		off += segLen - 2
		if marker == 0xe1 && len(payload) >= 14 && bytes.Equal(payload[:6], []byte("Exif\x00\x00")) {
			return parseTIFFOrientation(payload[6:])
		}
	}
	return 1
}

func parseTIFFOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch {
	case tiff[0] == 'I' && tiff[1] == 'I':
		bo = binary.LittleEndian
	case tiff[0] == 'M' && tiff[1] == 'M':
		bo = binary.BigEndian
	default:
		return 1
	}
	if bo.Uint16(tiff[2:4]) != 0x002a {
		return 1
	}
	ifdOff := int(bo.Uint32(tiff[4:8]))
	if ifdOff < 8 || ifdOff+2 > len(tiff) {
		return 1
	}
	count := int(bo.Uint16(tiff[ifdOff : ifdOff+2]))
	entOff := ifdOff + 2
	for i := 0; i < count; i++ {
		if entOff+12 > len(tiff) {
			return 1
		}
		tag := bo.Uint16(tiff[entOff : entOff+2])
		typ := bo.Uint16(tiff[entOff+2 : entOff+4])
		if tag == 0x0112 && typ == 3 { // SHORT
			val := int(bo.Uint16(tiff[entOff+8 : entOff+10]))
			if val >= 1 && val <= 8 {
				return val
			}
			return 1
		}
		entOff += 12
	}
	return 1
}

// applyEXIFOrientation transforms img according to EXIF orientation tags 1..8.
func applyEXIFOrientation(img image.Image, orient int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || orient <= 1 || orient > 8 {
		return img
	}
	outW, outH := w, h
	if orient >= 5 && orient <= 8 {
		outW, outH = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, outW, outH))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := img.At(b.Min.X+x, b.Min.Y+y)
			var dx, dy int
			switch orient {
			case 2: // flip horizontal
				dx, dy = w-1-x, y
			case 3: // rotate 180°
				dx, dy = w-1-x, h-1-y
			case 4: // flip vertical
				dx, dy = x, h-1-y
			case 5: // transpose
				dx, dy = y, x
			case 6: // rotate 90° CW
				dx, dy = h-1-y, x
			case 7: // transverse
				dx, dy = h-1-y, w-1-x
			case 8: // rotate 270° CW (90° CCW)
				dx, dy = y, w-1-x
			}
			dst.Set(dx, dy, c)
		}
	}
	return dst
}

// fitImageCells returns the target cell rectangle (cols x rows) preserving the
// image aspect ratio inside maxCols x maxRows assuming a 1:2 cell width:height ratio.
func fitImageCells(imgW, imgH, maxCols, maxRows int) (int, int) {
	if imgW <= 0 || imgH <= 0 || maxCols <= 0 || maxRows <= 0 {
		return 1, 1
	}
	const cellAspect = 2.0 // typical terminal cell height is ~2x cell width
	cellCols := maxCols
	cellRows := int(float64(imgH) * float64(cellCols) / (float64(imgW) * cellAspect))
	if cellRows > maxRows {
		cellRows = maxRows
		cellCols = int(float64(imgW) * float64(cellRows) * cellAspect / float64(imgH))
	}
	if cellCols < 1 {
		cellCols = 1
	}
	if cellRows < 1 {
		cellRows = 1
	}
	if cellCols > maxCols {
		cellCols = maxCols
	}
	if cellRows > maxRows {
		cellRows = maxRows
	}
	return cellCols, cellRows
}

// scaleImageDown scales img down using bilinear interpolation so it fits within
// maxW x maxH pixels without ever upscaling.
func scaleImageDown(img image.Image, maxW, maxH int) image.Image {
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 || (srcW <= maxW && srcH <= maxH) {
		return img
	}
	tw := maxW
	th := int(float64(srcH) * float64(tw) / float64(srcW))
	if th > maxH {
		th = maxH
		tw = int(float64(srcW) * float64(th) / float64(srcH))
	}
	if tw < 1 {
		tw = 1
	}
	if th < 1 {
		th = 1
	}
	nrgba := image.NewNRGBA(image.Rect(0, 0, srcW, srcH))
	for y := 0; y < srcH; y++ {
		for x := 0; x < srcW; x++ {
			nrgba.Set(x, y, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	dst := image.NewNRGBA(image.Rect(0, 0, tw, th))
	scaleX := float64(srcW) / float64(tw)
	scaleY := float64(srcH) / float64(th)
	for y := 0; y < th; y++ {
		sy := (float64(y)+0.5)*scaleY - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(sy)
		y1 := y0 + 1
		if y1 >= srcH {
			y1 = srcH - 1
		}
		fy := sy - float64(y0)
		for x := 0; x < tw; x++ {
			sx := (float64(x)+0.5)*scaleX - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(sx)
			x1 := x0 + 1
			if x1 >= srcW {
				x1 = srcW - 1
			}
			fx := sx - float64(x0)

			c00 := nrgba.NRGBAAt(x0, y0)
			c10 := nrgba.NRGBAAt(x1, y0)
			c01 := nrgba.NRGBAAt(x0, y1)
			c11 := nrgba.NRGBAAt(x1, y1)

			lerp := func(a, b, c, d uint8) uint8 {
				top := float64(a)*(1-fx) + float64(b)*fx
				bot := float64(c)*(1-fx) + float64(d)*fx
				v := top*(1-fy) + bot*fy
				if v < 0 {
					return 0
				}
				if v > 255 {
					return 255
				}
				return uint8(v + 0.5)
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: lerp(c00.R, c10.R, c01.R, c11.R),
				G: lerp(c00.G, c10.G, c01.G, c11.G),
				B: lerp(c00.B, c10.B, c01.B, c11.B),
				A: lerp(c00.A, c10.A, c01.A, c11.A),
			})
		}
	}
	return dst
}

// encodeKittyImage emits Kitty graphics protocol APC sequences placing img at
// 1-based terminal coordinates (startRow, startCol), sized to fit within
// maxCols x maxRows cells.
func encodeKittyImage(img image.Image, startRow, startCol, maxCols, maxRows int) (string, error) {
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 || maxCols <= 0 || maxRows <= 0 {
		return "", nil
	}
	cols, rows := fitImageCells(srcW, srcH, maxCols, maxRows)
	// Target Retina 2x cell resolution (8x16 logical * 2 = 16x32 px per cell), capped.
	pxW := cols * 16
	pxH := rows * 32
	if pxW > kittyMaxPxW {
		pxW = kittyMaxPxW
	}
	if pxH > kittyMaxPxH {
		pxH = kittyMaxPxH
	}
	if pxW < 1 {
		pxW = 1
	}
	if pxH < 1 {
		pxH = 1
	}
	scaled := scaleImageDown(img, pxW, pxH)

	var pngBuf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&pngBuf, scaled); err != nil {
		return "", err
	}
	payload := base64.StdEncoding.EncodeToString(pngBuf.Bytes())

	var sb strings.Builder
	// Move cursor to top-left cell of the image pane area.
	fmt.Fprintf(&sb, "\x1b[%d;%dH", startRow, startCol)
	if len(payload) <= kittyChunkSize {
		fmt.Fprintf(&sb, "\x1b_Ga=T,f=100,q=2,c=%d,r=%d;%s\x1b\\", cols, rows, payload)
		return sb.String(), nil
	}
	for off := 0; off < len(payload); off += kittyChunkSize {
		end := off + kittyChunkSize
		more := 1
		if end >= len(payload) {
			end = len(payload)
			more = 0
		}
		chunk := payload[off:end]
		if off == 0 {
			fmt.Fprintf(&sb, "\x1b_Ga=T,f=100,q=2,c=%d,r=%d,m=%d;%s\x1b\\", cols, rows, more, chunk)
		} else {
			fmt.Fprintf(&sb, "\x1b_Gm=%d;%s\x1b\\", more, chunk)
		}
	}
	return sb.String(), nil
}

// renderImageHalfBlocks renders img using ANSI truecolor upper-half-block glyphs
// as a fallback when Kitty graphics output is disabled.
func renderImageHalfBlocks(img image.Image, maxW, maxH int) []string {
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil
	}
	tw := maxW
	th := int(float64(srcH) * float64(tw) / float64(srcW))
	if th > maxH {
		th = maxH
		tw = int(float64(srcW) * float64(th) / float64(srcH))
	}
	if tw < 1 {
		tw = 1
	}
	if th < 2 {
		th = 2
	}
	if th%2 != 0 {
		th++
	}
	out := make([]string, 0, th/2)
	for y := 0; y < th; y += 2 {
		var line strings.Builder
		for x := 0; x < tw; x++ {
			sx := b.Min.X + (x*srcW)/tw
			syTop := b.Min.Y + (y*srcH)/th
			syBot := b.Min.Y + ((y+1)*srcH)/th
			if syBot >= b.Max.Y {
				syBot = b.Max.Y - 1
			}
			r1, g1, b1, _ := img.At(sx, syTop).RGBA()
			r2, g2, b2, _ := img.At(sx, syBot).RGBA()
			fmt.Fprintf(&line, "\x1b[38;2;%d;%d;%dm\x1b[48;2;%d;%d;%dm▀",
				r1>>8, g1>>8, b1>>8, r2>>8, g2>>8, b2>>8)
		}
		line.WriteString("\x1b[0m")
		out = append(out, line.String())
	}
	return out
}
