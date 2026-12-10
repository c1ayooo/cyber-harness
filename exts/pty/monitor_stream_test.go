package pty

// A session that ends inside one monitor interval must still deliver its last
// output before Closed. This is the file-transfer case: progress and the Done
// frame are written in one burst and the session exits immediately, so the
// registry's final drain races the Wait goroutine that removes the stream.
// The router must flush the buffered tail itself instead of letting the
// drain's mapping check drop it.

import (
	"context"
	"testing"
	"time"

	ptypb "github.com/chainreactors/cyber/aop/pty"
	runtimeproc "github.com/chainreactors/utils/proc"
)

type burstManager struct {
	info   runtimeproc.Info
	output []byte
	done   chan struct{}
}

func (m *burstManager) List() []runtimeproc.Info { return []runtimeproc.Info{m.info} }
func (m *burstManager) Get(id string) (runtimeproc.Info, bool) {
	return m.info, id == m.info.ID
}
func (m *burstManager) Write(string, []byte) error    { return nil }
func (m *burstManager) Resize(string, int, int) error { return nil }
func (m *burstManager) Kill(string) error             { return nil }

func (m *burstManager) SnapshotBytes(string, int) ([]byte, int64, error) {
	return append([]byte(nil), m.output...), int64(len(m.output)), nil
}

// MonitorFrom's end-of-session drain arrives late on purpose: the Wait
// goroutine reaches the stream table first, which is exactly the ordering that
// used to drop the burst.
func (m *burstManager) MonitorFrom(ctx context.Context, _ string, offset int64, _ time.Duration, push func([]byte)) error {
	go func() {
		select {
		case <-m.done:
		case <-ctx.Done():
			return
		}
		time.Sleep(20 * time.Millisecond)
		if int64(len(m.output)) > offset {
			push(append([]byte(nil), m.output[offset:]...))
		}
	}()
	return nil
}

func (m *burstManager) Wait(ctx context.Context, _ string, _ time.Duration) (runtimeproc.Info, error) {
	select {
	case <-m.done:
		return m.info, nil
	case <-ctx.Done():
		return runtimeproc.Info{}, ctx.Err()
	}
}

func TestMonitorFlushesBurstBeforeClosed(t *testing.T) {
	manager := &burstManager{
		info:   runtimeproc.Info{ID: "session-1", Kind: "file", State: runtimeproc.StateRunning},
		output: []byte("progress\ndone\n"),
		done:   make(chan struct{}),
	}
	messages := make(chan *ptypb.ProtocolMessage, 8)
	newRouter(manager).monitor(context.Background(), "stream-1", "session-1", 0, collect(messages))

	close(manager.done)
	var output []byte
	for {
		message := readMessage(t, messages)
		switch {
		case message.GetOutput() != nil:
			output = append(output, message.GetOutput().GetData()...)
		case message.GetClosed() != nil:
			if string(output) != string(manager.output) {
				t.Fatalf("output before closed = %q, want %q", output, manager.output)
			}
			return
		}
	}
}
