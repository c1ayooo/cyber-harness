package sessionexec

import (
	"strings"
	"testing"
)

// The tool description is the only place a model learns what the three modes
// buy: the schema fields carry names, defaults and enums, but not the context
// boundary or how the result comes back. The old one-line description said
// "sync/async/fork" without stating the fork boundary, the background
// completion message or the parent-owned lifetime, so a model could not choose
// a mode from it. This pins the model-visible contract; a passing test before
// this patch would have to find none of the boundary words.
func TestSubagentToolDescriptionNamesModesAndBoundaries(t *testing.T) {
	desc := (&Tool{}).Description()
	for _, want := range []string{
		"sync", "async", "fork",
		"last complete tool batch",
		"subagent_completion",
		"children never write the parent's record",
		"sessions end with the parent session",
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("tool description missing %q:\n%s", want, desc)
		}
	}
}

// A parent that delegated in the background and then said everything it had to
// say is not finished: the loop holds a final answer while inbox producers are
// active and reads each report at the next turn (agent.StandardLoop). The
// description said a background child "reports back later" but not where the
// report lands or that the task holds for it, so parents either polled with
// inbox_wait — which any incoming message ends — or treated a final answer as
// the end of the child's work (Saker r_ubdgfto, 2026-12-11). This pins the two
// facts and their scope: only async and fork are background; sync returns in
// the call and has no report to wait for.
func TestSubagentToolDescriptionStatesBackgroundReportsHoldAFinalAnswer(t *testing.T) {
	desc := (&Tool{}).Description()
	for _, want := range []string{
		"A background child's report enters your context at your next turn",
		"While background children are still running, a final answer does not end the task",
		"so a child needs no separate wait",
		// Scope: the hold is stated for background children, and sync is the
		// foreground mode.
		"sync (fresh context, foreground:",
		"async (fresh context, background:",
		"background: for a branch attempt on an established footing",
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("tool description missing %q:\n%s", want, desc)
		}
	}
}
