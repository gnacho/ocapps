// Package thumb - thumbnail generation and on-disk cache.
// Decodes JPEG/PNG/GIF/WebP and HEIC/HEIF (pure Go HEVC decoder,
// no CGo and no libvips: gen2brain/h265 registers the format in image.Decode).
// Formats without a decoder (RAW) return ErrUnsupported: the API then serves
// the original or a placeholder.
package thumb

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/gen2brain/h265/heic"
	"github.com/gnacho/ocapps/internal/common/webdav"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

var ErrUnsupported = errors.New("format without a native decoder")

// Service generates and caches thumbnails. It is multi-owner (H8): it does
// NOT keep the DAV client - it arrives as a parameter with the credential of
// the owner of each request. The on-disk cache IS shared between users with no
// risk of collision: the cache key is sha1(href|etag|maxSize) and the href
// contains the space UUID of the user's personal space
// (/dav/spaces/<uuid>$<owner>/...), so two users NEVER generate the same key
// for different files (and for the same physical file of the same space the
// thumbnail is identical).
type Service struct {
	cacheDir string
	// decodeSem bounds how many thumbnails are decoded at the same time (#191).
	// Decoding a 12 MP HEIC peaks at ~100-200 MB: without a bound, a client
	// opening a grid of HEIC at once pushed the process to 1.5 GB and the OOM
	// killer took the whole service down on a 2 GB container. Cached
	// thumbnails never touch it, so the common path pays nothing.
	decodeSem chan struct{}
	// largeSem lets only one large image through at a time; it is taken before
	// decodeSem, so large images queue without holding a decode slot.
	largeSem chan struct{}
	// videoSem bounds how many ffmpeg processes run at the same time.
	videoSem chan struct{}
	// decodeFn is the image decoder; a field so tests can observe the bound
	// without depending on a slow real decoder.
	decodeFn func([]byte) (image.Image, error)
}

// maxDecodeConcurrency is how many thumbnails are decoded at once. Two keeps
// the peak bounded on a small container and the queue short for a grid.
const maxDecodeConcurrency = 2

// maxDecodePixels is the largest image a thumbnail is made from. Above it the
// API serves the original, as it does for a format without a decoder.
// At this size the process peaks at 0.6 GB with a baseline JPEG, 0.9 GB with a
// PNG and 1.2 GB with a HEIC or a 16-bit PNG.
const maxDecodePixels = 100_000_000

// maxProgressivePixels is the limit for a progressive JPEG: its decoder keeps
// every coefficient in memory, 1.9 GB at 100 megapixels without chroma
// subsampling, which does not fit in a 2 GB container.
const maxProgressivePixels = 50_000_000

// largePixels is the size from which an image takes largeSem. Phones and most
// cameras stay below it.
const largePixels = 25_000_000

func New(cacheDir string) (*Service, error) {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, err
	}
	return &Service{
		cacheDir:  cacheDir,
		decodeSem: make(chan struct{}, maxDecodeConcurrency),
		largeSem:  make(chan struct{}, 1),
		videoSem:  make(chan struct{}, maxVideoConcurrency),
		decodeFn:  decode,
	}, nil
}

// cacheVersion salts the cache key: bump it whenever the generation of a
// thumbnail changes, so the entries produced by the previous code are not
// served (v2 applies the EXIF orientation, the v1 thumbnails are sideways; v3
// puts white behind a transparent image, the v2 ones have it on black).
const cacheVersion = "v3"

func cacheKey(href, etag string, maxSize int) string {
	h := sha1.Sum([]byte(fmt.Sprintf("%s|%s|%s|%d", cacheVersion, href, etag, maxSize)))
	return hex.EncodeToString(h[:]) + ".jpg"
}

// maxVideoConcurrency is how many ffmpeg processes run at once.
const maxVideoConcurrency = 2

// videoFormats are the containers ffmpeg may open. It picks the format from the
// content, and a playlist or a manifest would make it open other files.
const videoFormats = "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,mpegts,mpeg,mpegvideo,flv,asf,ogg"

// VideoPoster extracts a frame from the video with ffmpeg and caches it as JPEG.
// Downloads the video to a temporary file (ffmpeg needs to seek inside the file).
func (s *Service) VideoPoster(ctx context.Context, dav *webdav.Client, href, etag string, maxSize int) (string, error) {
	key := "v" + cacheKey(href, etag, maxSize)
	out := filepath.Join(s.cacheDir, key[:2], key)
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}

	rc, _, err := dav.Download(ctx, href)
	if err != nil {
		return "", err
	}
	defer func() { _ = rc.Close() }()

	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return "", err
	}
	// Two requests can ask for the same poster at once, so each one works on its
	// own temporary files.
	f, err := os.CreateTemp(filepath.Dir(out), key+".*.in")
	if err != nil {
		return "", err
	}
	tmpIn := f.Name()
	if _, err := io.Copy(f, io.LimitReader(rc, 2<<30)); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpIn)
		return "", err
	}
	// the input file has to be complete before ffmpeg reads it: a Close that
	// fails means the copy did not reach the disk
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpIn)
		return "", err
	}
	defer func() { _ = os.Remove(tmpIn) }()

	if err := acquire(ctx, s.videoSem); err != nil {
		return "", err
	}
	defer func() { <-s.videoSem }()

	tmpOut := tmpIn + ".tmp.jpg" // ffmpeg infers the format from the extension
	// first attempt at second 1, if the video is shorter, from the beginning
	for _, ss := range []string{"1", "0"} {
		cmd := exec.CommandContext(ctx, "ffmpeg", "-y", "-format_whitelist", videoFormats, "-ss", ss, "-i", tmpIn,
			"-frames:v", "1", "-vf", fmt.Sprintf("scale=%d:-1", maxSize), tmpOut)
		if err := cmd.Run(); err == nil {
			if st, err := os.Stat(tmpOut); err == nil && st.Size() > 0 {
				return out, os.Rename(tmpOut, out)
			}
		}
		_ = os.Remove(tmpOut)
	}
	return "", errors.New("ffmpeg could not extract a frame")
}

// isHEIC sniffs the ftyp box at offset 4: every valid ISOBMFF file carries it
// there, and the heic/mif1 brands are handled by the gen2brain/h265 decoder.
func isHEIC(data []byte) bool {
	return len(data) >= 8 && string(data[4:8]) == "ftyp"
}

// decode turns the downloaded bytes into an image. HEIC/HEIF goes through
// heic.Decode with AutoRotate (the container carries the rotation of a phone
// photo in irot/imir/clap); the rest goes through the image.Decode registry.
func decode(data []byte) (image.Image, error) {
	if isHEIC(data) {
		return heic.Decode(bytes.NewReader(data), heic.Options{AutoRotate: true, FrameSizeLimit: maxDecodePixels})
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// pixels reads the size of the image from its header, without decoding it. The
// decoders reject a file whose image data does not match that header.
func pixels(data []byte) (int64, error) {
	var cfg image.Config
	var err error
	if isHEIC(data) {
		cfg, err = heic.DecodeConfig(bytes.NewReader(data))
	} else {
		cfg, _, err = image.DecodeConfig(bytes.NewReader(data))
	}
	return int64(cfg.Width) * int64(cfg.Height), err
}

// isProgressiveJPEG looks for the progressive frame header (SOF2). Those bytes
// cannot appear in compressed image data, where 0xFF is always escaped.
func isProgressiveJPEG(data []byte) bool {
	return bytes.HasPrefix(data, []byte{0xFF, 0xD8}) && bytes.Contains(data, []byte{0xFF, 0xC2, 0x00})
}

// acquire waits for a place in sem, honouring the request context: a client
// that goes away while queued must not keep a slot or a decode running.
func acquire(ctx context.Context, sem chan struct{}) error {
	select {
	case sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Get returns the path of the cached thumbnail, generating it when needed.
// maxSize is the long side. It is served as a quality 80 progressive JPEG.
// dav is the client of the session of the asset owner (H8).
func (s *Service) Get(ctx context.Context, dav *webdav.Client, href, etag string, maxSize int) (string, error) {
	key := cacheKey(href, etag, maxSize)
	out := filepath.Join(s.cacheDir, key[:2], key)
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}

	rc, _, err := dav.Download(ctx, href)
	if err != nil {
		return "", err
	}
	defer func() { _ = rc.Close() }()

	// defensive limit: 60 MB per photo. The bytes are kept because the HEIC
	// decoder seeks inside the container and the JPEG needs them to read the
	// EXIF orientation.
	data, err := io.ReadAll(io.LimitReader(rc, 60<<20))
	if err != nil {
		return "", err
	}
	dst, err := s.render(ctx, data, maxSize)
	if err != nil {
		return "", err
	}

	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(out), key+".*.tmp")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	err = jpeg.Encode(f, dst, &jpeg.Options{Quality: 80})
	// the thumbnail is only renamed into the cache when it is complete on disk:
	// a Close that fails after a good Encode means a truncated file
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return out, os.Rename(tmp, out)
}

// render decodes the image and scales it down. The slots are released on
// return, before the (small) thumbnail is encoded and written. A decoder that
// panics on a malformed file counts as unsupported: some thumbnails are made
// outside an HTTP handler, where nothing else would recover.
func (s *Service) render(ctx context.Context, data []byte, maxSize int) (_ *image.RGBA, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: decoder: %v", ErrUnsupported, r)
		}
	}()
	px, err := pixels(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	if px > maxDecodePixels || (px > maxProgressivePixels && isProgressiveJPEG(data)) {
		return nil, fmt.Errorf("%w: image of %d megapixels", ErrUnsupported, px/1_000_000)
	}
	if px > largePixels {
		if err := acquire(ctx, s.largeSem); err != nil {
			return nil, err
		}
		defer func() { <-s.largeSem }()
	}
	if err := acquire(ctx, s.decodeSem); err != nil {
		return nil, err
	}
	defer func() { <-s.decodeSem }()
	img, derr := s.decodeFn(data)
	if derr != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupported, derr)
	}
	// HEIC comes out already rotated (AutoRotate applies irot/imir/clap); the
	// rest carries the rotation in the EXIF orientation, which the decoder
	// ignores.
	if !isHEIC(data) {
		img = ApplyOrientation(img, Orientation(data))
	}

	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w > maxSize || h > maxSize {
		if w >= h {
			h = h * maxSize / w
			w = maxSize
		} else {
			w = w * maxSize / h
			h = maxSize
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	// JPEG carries no alpha channel and a fresh RGBA is transparent *black*, so
	// compositing a transparent source straight onto it encodes every
	// see-through pixel as black. Logos and email signatures are dark ink on
	// nothing, which turns them into black squares. White is the background
	// here because the thumbnail is a cached JPEG shared by every client and
	// every theme, and dark ink stays readable on it.
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	return dst, nil
}
