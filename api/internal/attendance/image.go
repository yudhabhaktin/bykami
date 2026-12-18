package attendance

import (
	"bytes"
	"image"
	"image/jpeg"
	_ "image/png" // register the PNG decoder
	"math"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // register the WebP decoder
)

const (
	// PhotoMaxUploadBytes is the server-side hard cap on the uploaded file.
	PhotoMaxUploadBytes = 512000
	// photoMaxPixels guards the decoder against a decompression bomb: a
	// 512 KB file can describe a 30,000 x 30,000 image and OOM a 1 GiB box.
	photoMaxPixels = 40_000_000
	// photoMaxEdge is the longest edge the stored image is resized to.
	photoMaxEdge = 1024
	// photoJPEGQuality is the server's re-encode quality. The client may have
	// compressed harder; the server never trusts the file it was handed.
	photoJPEGQuality = 75
)

// ProcessPhoto validates and normalises a check-in photo.
//
// The file is decoded (JPEG, PNG or WebP), checked for at least 200x200 pixels,
// resized so its longest edge is at most 1024 pixels, and re-encoded as JPEG at
// quality 75. Decoding and re-encoding is also what strips EXIF metadata — the
// stored bytes contain pixels and nothing client-written.
func ProcessPhoto(raw []byte) ([]byte, *APIError) {
	if len(raw) == 0 {
		return nil, errPhotoRequired
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, errPhotoInvalid
	}
	if cfg.Width < 200 || cfg.Height < 200 {
		return nil, apiErrDetails(400, "PHOTO_INVALID_FORMAT", errPhotoInvalid.Message,
			map[string]any{"width": cfg.Width, "height": cfg.Height, "min": 200})
	}
	if cfg.Width*cfg.Height > photoMaxPixels {
		return nil, errPhotoInvalid
	}

	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errPhotoInvalid
	}

	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, errPhotoInvalid
	}
	if max(w, h) > photoMaxEdge {
		scale := float64(photoMaxEdge) / float64(max(w, h))
		nw := int(math.Round(float64(w) * scale))
		nh := int(math.Round(float64(h) * scale))
		if nw < 1 {
			nw = 1
		}
		if nh < 1 {
			nh = 1
		}
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
		img = dst
	}

	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: photoJPEGQuality}); err != nil {
		return nil, apiErr(500, "PHOTO_PROCESSING_FAILED", "Could not process the photo.")
	}
	return out.Bytes(), nil
}
