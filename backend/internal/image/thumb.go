package image

import (
	"bytes"
	"fmt"
	goimage "image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	_ "image/gif"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// ThumbWidths are the widths a cover can be resized to; requests snap up to one, so each cover has a few cached sizes at most.
var ThumbWidths = []int{128, 256, 384, 512, 768}

// maxThumbPixels caps what is decoded to resize; anything bigger is served as it is.
const maxThumbPixels = 40_000_000

// thumbSlots bounds how many covers are decoded at once, since each holds its full bitmap in memory.
var thumbSlots = make(chan struct{}, max(2, runtime.NumCPU()/2))

// SnapWidth returns the smallest thumbnail width of at least w, or 0 for full size.
func SnapWidth(w int) int {
	if w <= 0 {
		return 0
	}
	for _, tw := range ThumbWidths {
		if w <= tw {
			return tw
		}
	}
	return 0
}

// Thumbnail returns a copy of src at most width pixels wide, saved beside src; it returns src when src is narrow enough or can't be resized.
func Thumbnail(src string, width int) (string, error) {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	base := strings.TrimSuffix(src, filepath.Ext(src)) + fmt.Sprintf("-w%d", width)
	if p, ok := freshThumb(base, srcInfo); ok {
		return p, nil
	}

	thumbSlots <- struct{}{}
	defer func() { <-thumbSlots }()
	// Another request may have made it while this one waited.
	if p, ok := freshThumb(base, srcInfo); ok {
		return p, nil
	}

	data, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	cfg, _, err := goimage.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= width || cfg.Width*cfg.Height > maxThumbPixels {
		return src, nil
	}
	img, _, err := goimage.Decode(bytes.NewReader(data))
	if err != nil {
		return src, nil
	}

	b := img.Bounds()
	h := max(1, (b.Dy()*width+b.Dx()/2)/b.Dx())
	dst := goimage.NewRGBA(goimage.Rect(0, 0, width, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)

	var buf bytes.Buffer
	path := base + ".jpg"
	if o, ok := img.(interface{ Opaque() bool }); ok && !o.Opaque() {
		path = base + ".png"
		err = png.Encode(&buf, dst)
	} else {
		err = jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 85})
	}
	if err != nil {
		return "", fmt.Errorf("encoding thumbnail of %s: %w", src, err)
	}
	if err := writeAtomic(path, &buf); err != nil {
		return "", err
	}
	return path, nil
}

// freshThumb finds a thumbnail made since src was last written.
func freshThumb(base string, src os.FileInfo) (string, bool) {
	for _, ext := range []string{".jpg", ".png"} {
		p := base + ext
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && !st.ModTime().Before(src.ModTime()) {
			return p, true
		}
	}
	return "", false
}
