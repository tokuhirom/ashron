package media

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"slices"
	"testing"
)

func pngFile(t *testing.T, path string, w, h int) {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAttachments(t *testing.T) {
	t.Chdir(t.TempDir())
	pngFile(t, "a.png", 3, 2)
	pngFile(t, "with space.PNG", 3, 2)
	images, err := Attachments("compare @a.png with\n@with\\ space.PNG and @a.png, mail me@a.png, see @main.go and @missing.png")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, img := range images {
		names = append(names, img.Name)
	}
	if !slices.Equal(names, []string{"a.png", "with space.PNG"}) {
		t.Errorf("names = %q", names)
	}
	if err := os.WriteFile("fake.png", []byte("text"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Attachments("@fake.png"); err == nil {
		t.Error("a file that is no image must be reported")
	}
}

func TestImagePath(t *testing.T) {
	for ref, want := range map[string]string{
		"a.png": "a.png", "a.png.": "a.png", "a.png,": "a.png", "dir/b.JPEGを見て": "dir/b.JPEG",
		"a.png.bak": "", "a.pngx": "", "main.go": "",
	} {
		if got := imagePath(ref); got != want {
			t.Errorf("imagePath(%q) = %q, want %q", ref, got, want)
		}
	}
}

func TestLargeImageIsScaledDown(t *testing.T) {
	t.Chdir(t.TempDir())
	pngFile(t, "big.png", 3000, 1500)
	img, err := Load("big.png")
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(img.Data))
	if err != nil || cfg.Width != 2000 || cfg.Height != 1000 {
		t.Errorf("got %dx%d, %v", cfg.Width, cfg.Height, err)
	}
}
