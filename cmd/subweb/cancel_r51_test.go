package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestR51MigrationReaderCancellation(t *testing.T) {
	t.Run("already canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := readMigrationEntriesWithLimitsContext(ctx, strings.NewReader("[]"), 1<<20, 100); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	done := make(chan error, 1)
	go func() { _, err := readMigrationEntriesWithLimitsContext(ctx, r, 1<<20, 100); done <- err }()
	if _, err := w.Write([]byte("[")); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked migration reader")
	}
}

func TestR52OSPipeCancellation(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := readMigrationEntriesWithLimitsContext(ctx, cancellableInput(ctx, r), 1024, 10)
		result <- err
	}()
	time.Sleep(10 * time.Millisecond)
	start := time.Now()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("OS pipe cancellation blocked")
	}
	t.Logf("elapsed=%s", time.Since(start))
}
