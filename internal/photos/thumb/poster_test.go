package thumb

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gnacho/ocapps/internal/common/webdav"
)

func posterService(t *testing.T, h http.HandlerFunc) (*Service, *webdav.Client) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	svc, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return svc, webdav.New(srv.URL, "u", "t")
}

// fakeFFmpeg puts a script in the PATH; $in and $out are the two files.
func fakeFFmpeg(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	body := "#!/bin/sh\nwhile [ $# -gt 1 ]; do [ \"$1\" = -i ] && in=$2; shift; done; out=$1\n" + script + "\n"
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestVideoPosterTwiceAtTheSameTime(t *testing.T) {
	fakeFFmpeg(t, `cp "$in" "$out"`)
	started, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	svc, dav := posterService(t, func(w http.ResponseWriter, _ *http.Request) {
		first := false
		once.Do(func() { first = true })
		_, _ = io.WriteString(w, "half")
		if first {
			w.(http.Flusher).Flush()
			close(started)
			<-resume
		}
		_, _ = io.WriteString(w, " and half")
	})

	slow := make(chan error, 1)
	go func() {
		_, err := svc.VideoPoster(context.Background(), dav, "/v.mp4", "e", 200)
		slow <- err
	}()
	<-started
	// The first request has part of the video on disk when the second one runs.
	for i := 0; i < 100; i++ {
		if m, _ := filepath.Glob(filepath.Join(svc.cacheDir, "*", "*.in")); len(m) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	out, err := svc.VideoPoster(context.Background(), dav, "/v.mp4", "e", 200)
	close(resume)
	if err != nil {
		t.Fatalf("second request: %v", err)
	}
	if err := <-slow; err != nil {
		t.Fatalf("first request: %v", err)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "half and half" {
		t.Fatalf("poster = %q, %v", b, err)
	}
	if m, _ := filepath.Glob(filepath.Join(svc.cacheDir, "*", "*")); len(m) != 1 {
		t.Fatalf("temporary files left: %v", m)
	}
}

func TestVideoPosterLimitsFFmpeg(t *testing.T) {
	dir := t.TempDir()
	fakeFFmpeg(t, fmt.Sprintf(`touch %[1]s/$$.run; ls %[1]s/*.run | wc -l >> %[1]s/log; sleep 0.2; rm %[1]s/$$.run; cp "$in" "$out"`, dir))
	svc, dav := posterService(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "video") })

	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.VideoPoster(context.Background(), dav, fmt.Sprintf("/%d.mp4", i), "e", 200); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	log, err := os.ReadFile(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range string(log) {
		if c > '0'+maxVideoConcurrency {
			t.Fatalf("processes at the same time:\n%s", log)
		}
	}
}

// A file that only points to another one is not a video.
func TestVideoPosterOnlyOpensVideos(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	var list string
	svc, dav := posterService(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, list) })
	list = "ffconcat version 1.0\nfile other.mp4\n"
	for i := range 16 { // the list is stored in one of these folders
		dir := filepath.Join(svc.cacheDir, fmt.Sprintf("v%x", i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("ffmpeg", "-y", "-f", "lavfi", "-i", "testsrc=size=64x64:rate=1", "-t", "1",
			filepath.Join(dir, "other.mp4")).CombinedOutput(); err != nil {
			t.Fatalf("generate video: %v (%s)", err, out)
		}
	}
	if out, err := svc.VideoPoster(context.Background(), dav, "/v.mp4", "e", 64); err == nil {
		t.Fatalf("poster %s made from another file", out)
	}
}
