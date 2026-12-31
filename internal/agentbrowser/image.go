package agentbrowser

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
)

// The image a model sees of a screenshot: models scale larger images down
// anyway, so pixels past modelLongEdge only cost tokens, and a JPEG at this
// quality reads text as well as the PNG at a fraction of its size.
const (
	modelLongEdge    = 1568
	modelJPEGQuality = 80
)

// modelImage is the JPEG a model sees of a PNG capture: the same pixels,
// scaled down so the long edge is at most modelLongEdge.
func modelImage(capture []byte) ([]byte, error) {
	src, err := png.Decode(bytes.NewReader(capture))
	if err != nil {
		return nil, fmt.Errorf("read the screenshot: %w", err)
	}
	bounds := src.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if long := max(width, height); long > modelLongEdge {
		width, height = max(1, (width*modelLongEdge+long/2)/long), max(1, (height*modelLongEdge+long/2)/long)
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, shrink(src, width, height), &jpeg.Options{Quality: modelJPEGQuality}); err != nil {
		return nil, fmt.Errorf("encode the screenshot: %w", err)
	}
	return out.Bytes(), nil
}

// shrink scales src down to width by height, each pixel the average of the
// source pixels it covers, which keeps thin lines and small text legible. It
// never scales up: a screenshot within the size is copied as it is.
func shrink(src image.Image, width, height int) image.Image {
	bounds := src.Bounds()
	if bounds.Dx() == width && bounds.Dy() == height {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		top, bottom := bounds.Min.Y+y*bounds.Dy()/height, bounds.Min.Y+(y+1)*bounds.Dy()/height
		for x := range width {
			left, right := bounds.Min.X+x*bounds.Dx()/width, bounds.Min.X+(x+1)*bounds.Dx()/width
			var r, g, b, a, n uint64
			for sy := top; sy < max(bottom, top+1); sy++ {
				for sx := left; sx < max(right, left+1); sx++ {
					cr, cg, cb, ca := src.At(sx, sy).RGBA()
					r, g, b, a, n = r+uint64(cr), g+uint64(cg), b+uint64(cb), a+uint64(ca), n+1
				}
			}
			offset := dst.PixOffset(x, y)
			dst.Pix[offset], dst.Pix[offset+1], dst.Pix[offset+2], dst.Pix[offset+3] = uint8(r/n>>8), uint8(g/n>>8), uint8(b/n>>8), uint8(a/n>>8)
		}
	}
	return dst
}
