// Package media prepares images for the model.
package media

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	_ "image/gif" // decoder

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // decoder

	"github.com/tokuhirom/ashron/internal/api"
)

const (
	maxFileSize  = 20 << 20
	maxDimension = 2000            // pixels; providers scale larger images down anyway
	maxBytes     = 5 << 20 * 3 / 4 // 5 MiB as base64
	maxPixels    = 100_000_000
)

var mediaTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// IsImage reports whether a file that starts with head is an image that models
// can read.
func IsImage(head []byte) bool {
	return slices.Contains(mediaTypes, http.DetectContentType(head))
}

// IsImageFile reports whether the file is an image that models can read.
func IsImageFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	return IsImage(head[:n])
}

// Load reads an image file.
func Load(path string) (api.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return api.Image{}, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return api.Image{}, err
	}
	return FromBytes(path, data)
}

// FromBytes checks an image and scales it down if it is too large.
func FromBytes(name string, data []byte) (api.Image, error) {
	if len(data) > maxFileSize {
		return api.Image{}, fmt.Errorf("image %s is larger than %d MiB", name, maxFileSize>>20)
	}
	mediaType := http.DetectContentType(data)
	if !slices.Contains(mediaTypes, mediaType) {
		return api.Image{}, fmt.Errorf("%s is not a PNG, JPEG, GIF or WebP image", name)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return api.Image{}, fmt.Errorf("read image %s: %w", name, err)
	}
	if cfg.Width <= maxDimension && cfg.Height <= maxDimension && len(data) <= maxBytes {
		return api.Image{Name: name, MediaType: mediaType, Data: data}, nil
	}
	if cfg.Width*cfg.Height > maxPixels {
		return api.Image{}, fmt.Errorf("image %s is too large: %dx%d pixels", name, cfg.Width, cfg.Height)
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return api.Image{}, fmt.Errorf("read image %s: %w", name, err)
	}
	mediaType, data, err = shrink(src)
	if err != nil {
		return api.Image{}, fmt.Errorf("scale image %s: %w", name, err)
	}
	return api.Image{Name: name, MediaType: mediaType, Data: data}, nil
}

func shrink(src image.Image) (string, []byte, error) {
	size := src.Bounds().Size()
	scale := min(1, float64(maxDimension)/float64(max(size.X, size.Y)))
	dst := image.NewRGBA(image.Rect(0, 0, max(1, int(float64(size.X)*scale)), max(1, int(float64(size.Y)*scale))))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)

	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return "", nil, err
	}
	if buf.Len() <= maxBytes {
		return "image/png", buf.Bytes(), nil
	}
	for _, quality := range []int{85, 60, 30} {
		buf.Reset()
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
			return "", nil, err
		}
		if buf.Len() <= maxBytes {
			return "image/jpeg", buf.Bytes(), nil
		}
	}
	return "", nil, errors.New("it stays too large")
}

// Attachments loads the images that text refers to as @path. Spaces in a path
// are escaped with a backslash. Other files are left to the model, which can
// read them itself.
func Attachments(text string) ([]api.Image, error) {
	var images []api.Image
	var seen []string
	for _, ref := range references(text) {
		path := imagePath(ref)
		if path == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(path, "~/"); ok {
			if home, err := os.UserHomeDir(); err == nil {
				path = filepath.Join(home, rest)
			}
		}
		if slices.Contains(seen, path) {
			continue
		}
		seen = append(seen, path)
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
			continue // e.g. a mention of something else
		}
		img, err := Load(path)
		if err != nil {
			return nil, err
		}
		images = append(images, img)
	}
	return images, nil
}

var imageRef = regexp.MustCompile(`(?i)^.*?\.(?:png|jpe?g|gif|webp)`)

// imagePath returns the part of a reference that names an image, or "". Other
// text can follow directly, as in "@a.png, please" or "@a.pngを見て".
func imagePath(ref string) string {
	path := imageRef.FindString(ref)
	rest := ref[len(path):]
	if rest == "" || rest == "." {
		return path
	}
	if next := rest[0]; next == '.' || next == '_' || next == '-' || next == '/' ||
		'0' <= next && next <= '9' || 'a' <= next|0x20 && next|0x20 <= 'z' {
		return "" // a longer name, such as a.png.bak
	}
	return path
}

// references returns the words that start with @, without it.
func references(text string) []string {
	var refs []string
	var word strings.Builder
	inWord, escaped := false, false
	end := func() {
		if ref, ok := strings.CutPrefix(word.String(), "@"); ok && ref != "" {
			refs = append(refs, ref)
		}
		word.Reset()
		inWord = false
	}
	for _, r := range text {
		switch {
		case escaped:
			word.WriteRune(r)
			escaped = false
		case r == '\\' && inWord:
			escaped = true
		case unicode.IsSpace(r):
			end()
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	end()
	return refs
}
