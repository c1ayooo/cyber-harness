package pty

// Output delivery for one monitored stream (4zrcin fork).
//
// MonitorFrom polls on an interval and also drains once when the session ends.
// That final drain races the Wait goroutine that deletes the stream mapping:
// when a burst of output ends the session inside one interval (a file
// transfer's progress and Done frames are the observed case), the final drain
// loses the mapping check and its bytes are dropped, so the client sees a
// stream that closed without the result it was promised.
//
// Both paths therefore share one lock. The Wait goroutine takes it before
// deleting the stream, flushes whatever the monitor has not pushed from the
// session buffer, and only then sends Closed. A push that loses the race is
// discarded inside the lock instead of arriving after Closed.

import (
	"context"
	"sync"

	ptypb "github.com/chainreactors/cyber/aop/pty"
	procbus "github.com/chainreactors/cyber/core/proc"
)

type streamMonitor struct {
	mu     sync.Mutex
	offset int64
}

func (m *streamMonitor) push(streamID string, output []byte, allowed func() bool, send SendFunc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !allowed() {
		return
	}
	send(&ptypb.ProtocolMessage{Message: &ptypb.ProtocolMessage_Output{Output: &ptypb.Output{
		StreamId: streamID, Data: output,
	}}})
	m.offset += int64(len(output))
}

// monitorStream starts the incremental monitor and closes the stream after a
// final flush. The flush holds the same lock as push, so no output can slip
// between the last poll and Closed.
func (r *Router) monitorStream(ctx context.Context, cancel context.CancelFunc, streamID, sessionID string, offset int64, send SendFunc) {
	monitor := &streamMonitor{offset: offset}
	allowed := func() bool { return r.sessionForStream(streamID) == sessionID }
	err := r.mgr.MonitorFrom(ctx, sessionID, offset, r.monitorInterval, func(output []byte) {
		monitor.push(streamID, output, allowed, send)
	})
	if err != nil {
		cancel()
		r.releaseStream(streamID)
		r.sendError(send, streamID, err.Error())
		return
	}

	go func() {
		final, err := r.mgr.Wait(ctx, sessionID, 0)
		if err != nil {
			return
		}
		cancel()
		monitor.mu.Lock()
		defer monitor.mu.Unlock()
		r.mu.Lock()
		if r.sessions[streamID] != sessionID {
			r.mu.Unlock()
			return
		}
		delete(r.sessions, streamID)
		delete(r.cancels, streamID)
		delete(r.resizers, sessionID)
		r.mu.Unlock()
		// Flush what the monitor did not poll. Ask for one byte first so the
		// common case (nothing pending) does not copy the whole buffer. The
		// pending tail is the newest output; if the buffer dropped older bytes
		// because the monitor fell further behind than its capacity, the tail
		// is still what the caller is owed.
		if _, end, err := r.mgr.SnapshotBytes(sessionID, 1); err == nil && end > monitor.offset {
			if tail, _, err := r.mgr.SnapshotBytes(sessionID, int(end-monitor.offset)); err == nil && len(tail) > 0 {
				send(&ptypb.ProtocolMessage{Message: &ptypb.ProtocolMessage_Output{Output: &ptypb.Output{
					StreamId: streamID, Data: tail,
				}}})
			}
		}
		send(&ptypb.ProtocolMessage{Message: &ptypb.ProtocolMessage_Closed{Closed: &ptypb.Closed{
			StreamId: streamID, Session: procbus.SessionToProto(&final),
		}}})
	}()
}
