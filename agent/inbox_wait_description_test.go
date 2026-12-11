package agent

import (
	"strings"
	"testing"
)

// inbox_wait waits on the whole inbox: waitInbox has no sender filter, so a
// peer's or an operator's message ends it exactly as a background subagent's
// report does, and the tool result does not say which arrived. The description
// listed only the mechanics of the wait, so a parent that used it to wait for
// one child took an unrelated message for the report, and its supervisor read
// the wait itself as idling (Saker r_ubdgfto, 2026-12-11). The description
// names the behavior; filtering is not added, because a message from another
// sender is not something a wait should hide.
func TestInboxWaitDescriptionSaysItReturnsForAnyMessage(t *testing.T) {
	desc := (&InboxWaitTool{}).Description()
	for _, want := range []string{
		"It returns for any incoming message",
		"a peer, an operator, or a background subagent's report",
		"not for one sender alone",
		// The existing contract stays: the wait never consumes, and the
		// messages are read on the next turn.
		"without polling or ending the task",
		"Messages enter your context on the next turn",
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("inbox_wait description missing %q:\n%s", want, desc)
		}
	}
}
