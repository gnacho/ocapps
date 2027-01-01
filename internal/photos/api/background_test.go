package api

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// #229: the on-demand EXIF backlog outlives its request. StopBackground has to
// cancel it, wait for it to return and refuse new jobs, so the module can close
// the store without a job still writing to it.
func TestStopBackgroundCancelsWaitsAndRefuses(t *testing.T) {
	s := &Server{}
	var finished atomic.Bool
	started := make(chan struct{})
	if !s.goBackground(func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond) // still unwinding after the cancel
		finished.Store(true)
	}) {
		t.Fatal("a job was refused before the shutdown")
	}
	<-started

	if !s.StopBackground(5 * time.Second) {
		t.Fatal("StopBackground timed out")
	}
	if !finished.Load() {
		t.Fatal("StopBackground returned before the job finished")
	}
	if s.goBackground(func(context.Context) {}) {
		t.Fatal("a job was accepted after StopBackground")
	}
}
