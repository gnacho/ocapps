package thumb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/webdav"
)

// pngFixture returns a solid PNG of the given size.
func pngFixture(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 90, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode PNG: %v", err)
	}
	return buf.Bytes()
}

// imageServer serves body on every path and counts the requests.
func imageServer(t *testing.T, status int, ctype string, body []byte) (*httptest.Server, *int32) {
	t.Helper()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", ctype)
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// jpegSize decodes the JPEG at path and returns its dimensions.
func jpegSize(t *testing.T, path string) (int, int) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open thumbnail: %v", err)
	}
	defer func() { _ = f.Close() }()
	img, format, err := image.Decode(f)
	if err != nil {
		t.Fatalf("decode thumbnail: %v", err)
	}
	if format != "jpeg" {
		t.Fatalf("thumbnail format = %q, want jpeg", format)
	}
	return img.Bounds().Dx(), img.Bounds().Dy()
}

func TestNewCreatesCacheDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "thumbs")
	svc, err := New(dir)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if svc.cacheDir != dir {
		t.Fatalf("cache dir = %q, want %q", svc.cacheDir, dir)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		t.Fatalf("cache dir not created: %v", err)
	}
}

func TestNewFailsWhenPathIsFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("prepare file: %v", err)
	}
	if _, err := New(filepath.Join(file, "thumbs")); err == nil {
		t.Fatal("New must fail when the cache directory cannot be created")
	}
}

func TestCacheKeyIsStableAndSpecific(t *testing.T) {
	base := cacheKey("/dav/spaces/a/f.jpg", "etag-1", 400)
	if base != cacheKey("/dav/spaces/a/f.jpg", "etag-1", 400) {
		t.Fatal("cacheKey must be deterministic")
	}
	if !strings.HasSuffix(base, ".jpg") {
		t.Fatalf("cacheKey = %q, want a .jpg suffix", base)
	}
	cases := []string{
		cacheKey("/dav/spaces/a/f.jpg", "etag-2", 400), // another etag
		cacheKey("/dav/spaces/b/f.jpg", "etag-1", 400), // another space
		cacheKey("/dav/spaces/a/f.jpg", "etag-1", 800), // another size
	}
	for _, other := range cases {
		if other == base {
			t.Fatalf("cacheKey must differ per href, etag and size, got %q twice", base)
		}
	}
}

func TestGetScalesAndCaches(t *testing.T) {
	photo := pngFixture(t, 200, 100)
	srv, hits := imageServer(t, http.StatusOK, "image/png", photo)
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	dav := webdav.New(srv.URL, "user", "app-token")

	got, err := svc.Get(context.Background(), dav, "/dav/spaces/s/f.png", "etag-1", 50)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if w, h := jpegSize(t, got); w != 50 || h != 25 {
		t.Fatalf("thumbnail = %dx%d, want 50x25", w, h)
	}
	if n := atomic.LoadInt32(hits); n != 1 {
		t.Fatalf("downloads = %d, want 1", n)
	}

	// Second call: served from the cache, no new download.
	again, err := svc.Get(context.Background(), dav, "/dav/spaces/s/f.png", "etag-1", 50)
	if err != nil {
		t.Fatalf("Get (cached): %v", err)
	}
	if again != got {
		t.Fatalf("cached path = %q, want %q", again, got)
	}
	if n := atomic.LoadInt32(hits); n != 1 {
		t.Fatalf("downloads after the cache hit = %d, want 1", n)
	}

	// Different etag invalidates the entry.
	if _, err := svc.Get(context.Background(), dav, "/dav/spaces/s/f.png", "etag-2", 50); err != nil {
		t.Fatalf("Get (new etag): %v", err)
	}
	if n := atomic.LoadInt32(hits); n != 2 {
		t.Fatalf("downloads after the new etag = %d, want 2", n)
	}
}

func TestGetKeepsSmallImagesUntouched(t *testing.T) {
	srv, _ := imageServer(t, http.StatusOK, "image/png", pngFixture(t, 20, 10))
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	got, err := svc.Get(context.Background(), webdav.New(srv.URL, "u", "t"), "/dav/spaces/s/small.png", "e", 400)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if w, h := jpegSize(t, got); w != 20 || h != 10 {
		t.Fatalf("thumbnail = %dx%d, want 20x10", w, h)
	}
}

func TestGetRejectsFormatsWithoutDecoder(t *testing.T) {
	srv, _ := imageServer(t, http.StatusOK, "image/x-canon-cr2", []byte("not an image at all"))
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = svc.Get(context.Background(), webdav.New(srv.URL, "u", "t"), "/dav/spaces/s/raw.cr2", "e", 400)
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want ErrUnsupported", err)
	}
}

func TestGetPropagatesDownloadErrors(t *testing.T) {
	srv, _ := imageServer(t, http.StatusNotFound, "text/plain", []byte("gone"))
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = svc.Get(context.Background(), webdav.New(srv.URL, "u", "t"), "/dav/spaces/s/f.png", "e", 400)
	if err == nil {
		t.Fatal("Get must fail when the original cannot be downloaded")
	}
	if errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, a transport error is not ErrUnsupported", err)
	}
}

func TestVideoPosterServesTheCachedPoster(t *testing.T) {
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	key := "v" + cacheKey("/dav/spaces/s/v.mp4", "etag-1", 400)
	out := filepath.Join(svc.cacheDir, key[:2], key)
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatalf("prepare cache: %v", err)
	}
	if err := os.WriteFile(out, []byte("jpeg"), 0o600); err != nil {
		t.Fatalf("prepare cached poster: %v", err)
	}

	// A nil DAV client is safe here: a cache hit must not touch the network.
	got, err := svc.VideoPoster(context.Background(), nil, "/dav/spaces/s/v.mp4", "etag-1", 400)
	if err != nil {
		t.Fatalf("VideoPoster: %v", err)
	}
	if got != out {
		t.Fatalf("poster path = %q, want %q", got, out)
	}
}

func TestVideoPosterPropagatesDownloadErrors(t *testing.T) {
	srv, _ := imageServer(t, http.StatusNotFound, "text/plain", nil)
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = svc.VideoPoster(context.Background(), webdav.New(srv.URL, "u", "t"), "/dav/spaces/s/v.mp4", "e", 400)
	if err == nil {
		t.Fatal("VideoPoster must fail when the video cannot be downloaded")
	}
	if !strings.Contains(err.Error(), "download") {
		t.Fatalf("err = %v, want the download error", err)
	}
}

func TestETagMatchesTheCacheKey(t *testing.T) {
	got := ETag("/dav/spaces/s/f.jpg", "etag-1", 400)
	if want := `"` + cacheKey("/dav/spaces/s/f.jpg", "etag-1", 400) + `"`; got != want {
		t.Fatalf("ETag = %s, want %s", got, want)
	}
	if !strings.HasPrefix(got, `"`) || !strings.HasSuffix(got, `"`) {
		t.Fatalf("ETag = %s, want a quoted validator", got)
	}
	if ETag("/dav/spaces/s/f.jpg", "etag-2", 400) == got {
		t.Fatal("ETag must change with the etag of the original")
	}
}

func TestVideoETagIsDistinctFromTheImageETag(t *testing.T) {
	const href, etag = "/dav/spaces/s/v.mp4", "etag-1"
	got := VideoETag(href, etag, 400)
	if want := `"v2` + cacheKey(href, etag, 400) + `"`; got != want {
		t.Fatalf("VideoETag = %s, want %s", got, want)
	}
	// The old "v" validator was sent with cacheable redirects to the original
	// (#214): the current one must not match it.
	if got == `"v`+cacheKey(href, etag, 400)+`"` {
		t.Fatal("VideoETag must differ from the pre-#214 validator")
	}
	// The "v" prefix is what keeps a poster and an image of the same href
	// from sharing a validator.
	if got == ETag(href, etag, 400) {
		t.Fatal("VideoETag must differ from ETag")
	}
}

func TestVideoPosterFailsWhenNoFrameCanBeExtracted(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	// Not a video: ffmpeg fails on both attempts.
	srv, _ := imageServer(t, http.StatusOK, "application/octet-stream", []byte("this is not a video"))
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := svc.VideoPoster(context.Background(), webdav.New(srv.URL, "u", "t"), "/dav/spaces/s/v.mp4", "e", 400); err == nil {
		t.Fatal("VideoPoster must fail when no frame can be extracted")
	}
}

// transparentPNGFixture is the shape half this library turns out to be: a mark
// on a transparent background, which is what a logo or an email signature is.
func transparentPNGFixture(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := h / 3; y < 2*h/3; y++ {
		for x := w / 3; x < 2*w/3; x++ {
			img.Set(x, y, color.NRGBA{R: 220, G: 30, B: 30, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode PNG: %v", err)
	}
	return buf.Bytes()
}

func TestGetPutsWhiteBehindTransparency(t *testing.T) {
	srv, _ := imageServer(t, http.StatusOK, "image/png", transparentPNGFixture(t, 240, 240))
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	dav := webdav.New(srv.URL, "user", "app-token")

	got, err := svc.Get(context.Background(), dav, "/dav/spaces/s/firma.png", "etag-1", 60)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	f, err := os.Open(got)
	if err != nil {
		t.Fatalf("open thumbnail: %v", err)
	}
	defer func() { _ = f.Close() }()
	img, _, err := image.Decode(f)
	if err != nil {
		t.Fatalf("decode thumbnail: %v", err)
	}

	// The corner is transparent in the source. JPEG has no alpha, so whatever
	// sits behind it is what the gallery shows: on transparent black it is a
	// black square, which is the bug this covers.
	r, g, b, _ := img.At(2, 2).RGBA()
	const near = 0xF000 // JPEG is lossy, white does not come back exact
	if r < near || g < near || b < near {
		t.Fatalf("transparent corner = rgb(%d,%d,%d), want white: a transparent "+
			"image must not be composited onto black", r>>8, g>>8, b>>8)
	}

	// And the picture itself is still there: filling the canvas must not paint
	// over the content.
	cx, cy := img.Bounds().Dx()/2, img.Bounds().Dy()/2
	mr, mg, mb, _ := img.At(cx, cy).RGBA()
	if mr>>8 < 150 || mg>>8 > 110 || mb>>8 > 110 {
		t.Fatalf("centre of the mark = rgb(%d,%d,%d), want the red block", mr>>8, mg>>8, mb>>8)
	}
}

// TestGetBoundsConcurrentDecodes (#191): a grid of HEIC asks for many
// thumbnails at once; without a bound the decodes pile up and OOM-kill the
// service on a 2 GB container.
func TestGetBoundsConcurrentDecodes(t *testing.T) {
	srv, _ := imageServer(t, 200, "image/png", pngFixture(t, 40, 30))
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var cur, peak int32
	svc.decodeFn = func(data []byte) (image.Image, error) {
		n := atomic.AddInt32(&cur, 1)
		for {
			p := atomic.LoadInt32(&peak)
			if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		atomic.AddInt32(&cur, -1)
		return decode(data)
	}
	dav := webdav.NewBearer(srv.URL, "tok")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			href := fmt.Sprintf("/dav/spaces/x/p%d.png", i)
			if _, err := svc.Get(context.Background(), dav, href, fmt.Sprintf("e%d", i), 32); err != nil {
				t.Errorf("Get %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	if peak > maxDecodeConcurrency {
		t.Errorf("concurrent decodes peaked at %d, want at most %d", peak, maxDecodeConcurrency)
	}
}

// TestGetHonoursContextWhileWaitingForDecodeSlot: a client that leaves while
// queued must not keep waiting nor decode anything.
func TestGetHonoursContextWhileWaitingForDecodeSlot(t *testing.T) {
	srv, _ := imageServer(t, 200, "image/png", pngFixture(t, 40, 30))
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	release := make(chan struct{})
	started := make(chan struct{}, maxDecodeConcurrency)
	svc.decodeFn = func(data []byte) (image.Image, error) {
		started <- struct{}{}
		<-release
		return decode(data)
	}
	dav := webdav.NewBearer(srv.URL, "tok")
	var wg sync.WaitGroup
	// Fill every slot.
	for i := 0; i < maxDecodeConcurrency; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = svc.Get(context.Background(), dav, fmt.Sprintf("/x/p%d.png", i), fmt.Sprintf("e%d", i), 32)
		}(i)
	}
	for i := 0; i < maxDecodeConcurrency; i++ {
		<-started
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := svc.Get(ctx, dav, "/x/queued.png", "eq", 32); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded while every slot is busy", err)
	}
	close(release)
	wg.Wait()
}
