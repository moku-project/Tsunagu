package image

import (
	"bytes"
	goimage "image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTestImage(t *testing.T, path string, w, h int, alpha bool) {
	t.Helper()
	img := goimage.NewNRGBA(goimage.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := uint8(255)
			if alpha && x < w/2 {
				a = 0
			}
			img.Set(x, y, color.NRGBA{uint8(x), uint8(y), 90, a})
		}
	}
	var buf bytes.Buffer
	var err error
	if filepath.Ext(path) == ".png" {
		err = png.Encode(&buf, img)
	} else {
		err = jpeg.Encode(&buf, img, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func imageSize(t *testing.T, path string) (int, int) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg, _, err := goimage.DecodeConfig(f)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Width, cfg.Height
}

func TestSnapWidth(t *testing.T) {
	for in, want := range map[int]int{-5: 0, 0: 0, 1: 128, 128: 128, 129: 256, 500: 512, 768: 768, 769: 0, 4000: 0} {
		if got := SnapWidth(in); got != want {
			t.Errorf("SnapWidth(%d) = %d, want %d", in, got, want)
		}
	}
}

// A cover is shrunk once, reused while the original is unchanged, and remade when the original is replaced.
func TestThumbnailCachesUntilOriginalChanges(t *testing.T) {
	src := filepath.Join(t.TempDir(), "7.jpg")
	writeTestImage(t, src, 1000, 1500, false)

	p, err := Thumbnail(src, 256)
	if err != nil || filepath.Base(p) != "7-w256.jpg" {
		t.Fatalf("got %q, %v", p, err)
	}
	if w, h := imageSize(t, p); w != 256 || h != 384 {
		t.Fatalf("thumbnail is %dx%d, want 256x384", w, h)
	}
	made, _ := os.Stat(p)

	if again, _ := Thumbnail(src, 256); again != p {
		t.Fatalf("second call gave %q", again)
	}
	if st, _ := os.Stat(p); !st.ModTime().Equal(made.ModTime()) {
		t.Fatal("thumbnail was rewritten although the original didn't change")
	}

	writeTestImage(t, src, 600, 600, false)
	later := made.ModTime().Add(time.Second)
	if err := os.Chtimes(src, later, later); err != nil {
		t.Fatal(err)
	}
	p, _ = Thumbnail(src, 256)
	if w, h := imageSize(t, p); w != 256 || h != 256 {
		t.Fatalf("after replacing the original the thumbnail is %dx%d, want 256x256", w, h)
	}
}

func TestThumbnailKeepsSmallAndUnreadableOriginals(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "1.jpg")
	writeTestImage(t, small, 200, 300, false)
	if p, err := Thumbnail(small, 256); err != nil || p != small {
		t.Fatalf("narrow cover: got %q, %v; want the original", p, err)
	}
	junk := filepath.Join(dir, "2.jpg")
	if err := os.WriteFile(junk, []byte("<html>blocked</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p, err := Thumbnail(junk, 256); err != nil || p != junk {
		t.Fatalf("unreadable cover: got %q, %v; want the original", p, err)
	}
}

func TestThumbnailKeepsTransparency(t *testing.T) {
	src := filepath.Join(t.TempDir(), "3.png")
	writeTestImage(t, src, 800, 800, true)
	p, err := Thumbnail(src, 128)
	if err != nil || filepath.Ext(p) != ".png" {
		t.Fatalf("got %q, %v; want a PNG thumbnail", p, err)
	}
}
