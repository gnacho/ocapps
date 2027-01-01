package thumb

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"sync/atomic"
	"testing"
	"time"
)

// pngHeader is a PNG that declares w x h and carries no image data.
func pngHeader(w, h uint32) []byte {
	ihdr := binary.BigEndian.AppendUint32([]byte("IHDR"), w)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h)
	ihdr = append(ihdr, 8, 6, 0, 0, 0)
	b := binary.BigEndian.AppendUint32([]byte("\x89PNG\r\n\x1a\n"), uint32(len(ihdr)-4))
	b = append(b, ihdr...)
	return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(ihdr))
}

// jpegHeader is a JPEG that declares w x h with the given frame marker (0xC0
// baseline, 0xC2 progressive) and carries no image data.
func jpegHeader(marker byte, w, h uint16) []byte {
	b := []byte{0xFF, 0xD8, 0xFF, marker, 0x00, 0x11, 8}
	b = binary.BigEndian.AppendUint16(b, h)
	b = binary.BigEndian.AppendUint16(b, w)
	b = append(b, 3, 1, 0x11, 0, 2, 0x11, 0, 3, 0x11, 0)
	return append(b, 0xFF, 0xDA, 0x00, 0x0C, 3, 1, 0, 2, 0, 3, 0, 0, 63, 0)
}

func TestGetChecksTheSizeBeforeDecoding(t *testing.T) {
	cases := []struct {
		name    string
		data    []byte
		decoded bool
	}{
		{"png of 900 MP", pngHeader(30000, 30000), false},
		{"png of 99 MP", pngHeader(11500, 8600), true},
		{"baseline jpeg of 99 MP", jpegHeader(0xC0, 11500, 8600), true},
		{"baseline jpeg of 120 MP", jpegHeader(0xC0, 12000, 10000), false},
		{"progressive jpeg of 99 MP", jpegHeader(0xC2, 11500, 8600), false},
		{"progressive jpeg of 48 MP", jpegHeader(0xC2, 8000, 6000), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, err := New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			decoded := false
			svc.decodeFn = func([]byte) (image.Image, error) {
				decoded = true
				return image.NewRGBA(image.Rect(0, 0, 4, 3)), nil
			}
			_, err = svc.Get(context.Background(), bytesServer(t, c.data), "/a", "e", 400)
			if decoded != c.decoded {
				t.Errorf("decoded = %v, want %v (err %v)", decoded, c.decoded, err)
			}
			if !c.decoded && !errors.Is(err, ErrUnsupported) {
				t.Errorf("err = %v, want ErrUnsupported", err)
			}
		})
	}
}

func TestGetDecodesOneLargeImageAtATime(t *testing.T) {
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var cur, peak int32
	svc.decodeFn = func([]byte) (image.Image, error) {
		if n := atomic.AddInt32(&cur, 1); n > atomic.LoadInt32(&peak) {
			atomic.StoreInt32(&peak, n)
		}
		time.Sleep(20 * time.Millisecond)
		atomic.AddInt32(&cur, -1)
		return image.NewRGBA(image.Rect(0, 0, 4, 3)), nil
	}
	dav := bytesServer(t, pngHeader(8000, 6000))
	errs := make(chan error, 4)
	for i := range cap(errs) {
		go func() {
			_, err := svc.Get(context.Background(), dav, "/a", string(rune('a'+i)), 400)
			errs <- err
		}()
	}
	for range cap(errs) {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if peak != 1 {
		t.Errorf("large images decoded at once = %d, want 1", peak)
	}
}

// TestGetFreesTheSlotWhenADecoderPanics: otherwise a few broken files would
// leave every later thumbnail waiting for a slot.
func TestGetFreesTheSlotWhenADecoderPanics(t *testing.T) {
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dav := bytesServer(t, pngFixture(t, 40, 30))
	svc.decodeFn = func([]byte) (image.Image, error) { panic("broken file") }
	for range maxDecodeConcurrency + 1 {
		if _, err := svc.Get(context.Background(), dav, "/a", "e", 400); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("err = %v, want ErrUnsupported", err)
		}
	}
	svc.decodeFn = decode
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := svc.Get(ctx, dav, "/a", "e", 400); err != nil {
		t.Fatal(err)
	}
}
