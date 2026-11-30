package pty

import (
	"context"
	"testing"

	ptypb "github.com/chainreactors/cyber/aop/pty"
	runtimeproc "github.com/chainreactors/utils/proc"
)

// sshSourceManager is the fake session source seam: the SSH opener registers
// one running unit and the router sees it exactly like a shell.
type sshSourceManager struct {
	recordingManager
	sessions []runtimeproc.Info
}

func (m *sshSourceManager) List() []runtimeproc.Info { return m.sessions }
func (m *sshSourceManager) Get(id string) (runtimeproc.Info, bool) {
	for _, info := range m.sessions {
		if info.ID == id {
			return info, true
		}
	}
	return runtimeproc.Info{}, false
}

func TestSSHKindUsesTheSourceAndSingletonReattaches(t *testing.T) {
	manager := &sshSourceManager{recordingManager: recordingManager{output: []byte("ssh-ready\r\n")}}
	var opens int
	opener := func(_ context.Context, spec runtimeproc.OpenSpec) (runtimeproc.OpenResult, error) {
		opens++
		info := runtimeproc.Info{
			ID: "ssh-1", Kind: "ssh", Name: spec.Name, State: runtimeproc.StateRunning,
		}
		manager.sessions = []runtimeproc.Info{info}
		return runtimeproc.OpenResult{Info: info}, nil
	}
	router := newRouter(manager, WithOpener("ssh", opener))
	messages := make(chan *ptypb.ProtocolMessage, 8)
	send := collect(messages)

	open := func(stream string) {
		dispatch(t, router.Handler(), context.Background(), &ptypb.ProtocolMessage{Message: &ptypb.ProtocolMessage_Open{Open: &ptypb.Open{
			StreamId: stream, Kind: "ssh", Name: "ops-oc", Singleton: true, Cols: 100, Rows: 30,
		}}}, send)
	}
	open("stream-1")
	if opens != 1 {
		t.Fatalf("SSH source opens = %d, want 1", opens)
	}
	opened := readMessage(t, messages).GetOpened()
	if opened.GetSession().GetId() != "ssh-1" {
		t.Fatalf("opened = %+v", opened)
	}

	// A second browser attaching to the same connection is a singleton open:
	// it reuses the running unit instead of asking the source for another.
	open("stream-2")
	if opens != 1 {
		t.Fatalf("reattach called the SSH source again: opens=%d", opens)
	}
	attached := readMessage(t, messages).GetAttached()
	if attached.GetSession().GetId() != "ssh-1" {
		t.Fatalf("reattach session = %+v", attached)
	}
	output := readMessage(t, messages).GetOutput()
	if string(output.GetData()) != "ssh-ready\r\n" {
		t.Fatalf("reattach snapshot = %q", output.GetData())
	}

	dispatch(t, router.Handler(), context.Background(), &ptypb.ProtocolMessage{Message: &ptypb.ProtocolMessage_Input{Input: &ptypb.Input{
		StreamId: "stream-2", Data: []byte("whoami\r"),
	}}}, send)
	if len(manager.writes) != 1 || string(manager.writes[0]) != "whoami\r" {
		t.Fatalf("input did not reach the SSH source: %q", manager.writes)
	}
	dispatch(t, router.Handler(), context.Background(), &ptypb.ProtocolMessage{Message: &ptypb.ProtocolMessage_Resize{Resize: &ptypb.Resize{
		StreamId: "stream-2", Cols: 120, Rows: 40,
	}}}, send)
	if manager.resizeCols != 120 || manager.resizeRows != 40 {
		t.Fatalf("resize = %dx%d", manager.resizeCols, manager.resizeRows)
	}
}
