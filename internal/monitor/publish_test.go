package monitor

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestSnapshotDuringProcessScan(t *testing.T) {
	m := Monitor{Root: t.TempDir()}
	proc(t, m.Root, 101, 1, "worker", 0, 0, 0, "/")
	m.Tick(context.Background())
	before := m.Snapshot("live", Processes, "cpu")
	proc(t, m.Root, 102, 1, "second", 0, 0, 0, "/")
	path := m.path("proc/102/io")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); m.Tick(context.Background()) }()
	// Wait until the sampler reaches the FIFO, then hold the write end open.
	var w *os.File
	deadline := time.Now().Add(2 * time.Second)
	for {
		f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			w = f
			break
		}
		if !errors.Is(err, syscall.ENXIO) || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	defer func() { w.Close(); <-done }()
	got := make(chan Snapshot, 1)
	go func() { m.Containers(); got <- m.Snapshot("live", Processes, "cpu") }()
	select {
	case s := <-got:
		if !s.At.Equal(before.At) || len(s.Procs) != 1 {
			t.Fatalf("partial sample: %+v", s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reader waited for process scan")
	}
}
