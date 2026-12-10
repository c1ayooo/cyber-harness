package jev

// The private evidence projection budget (4zrcin ticket 34-16). JEV judges one
// text projection of the interaction: a synthetic system message carrying the
// deployment's system prompt plus the turn's messages, where system and
// unnamed user messages (the task book) are constraints that are never
// evicted. When the constraints alone exceed the budget the gate silently
// disengages — no event, no judgment. The upstream 32 KiB default is sized for
// short interactions; a deployment whose task book alone is larger (4zrcin's
// dispatch brief) raises `jev.projection_bytes` explicitly. The ceiling is the
// JEV provider's own request limit, beyond which no judgment can succeed, so a
// larger value is refused at load instead of failing on every turn.

const (
	// defaultProjectionBytes is upstream's projection budget: JEV's documented
	// 32 KiB private evidence projection. It is the engine default and stays so.
	defaultProjectionBytes = 32 << 10
	// maxProjectionBytes is the JEV provider request limit (the Claim context
	// bound): a projection at or beyond it cannot reach a judgment.
	maxProjectionBytes = 64 << 10
)

// projectionBytes is the private evidence projection budget this deployment
// runs with. The entry gate, the in-takeover re-projections, the evidence
// cache bound and the learning gate all read this one value, so a turn
// admitted under the budget is never re-projected under a different one.
func (e *Extension) projectionBytes() int {
	if e == nil || e.config.ProjectionBytes <= 0 {
		return defaultProjectionBytes
	}
	return e.config.ProjectionBytes
}
