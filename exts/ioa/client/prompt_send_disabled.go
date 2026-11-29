package client

// collaborationPromptSendDisabled is the fork's variant of the collaboration
// prompt for sessions whose tool entry refuses ioa send: it states the fact
// instead of teaching a call that can only fail. The read/inbox guidance is
// unchanged from the upstream text (4zdesign/26 D6).
const collaborationPromptSendDisabled = `IOA is ready in the configured space. Direct sending is disabled for this session.
New messages arrive automatically. Call inbox_wait only when the current task explicitly requires waiting for future messages. Otherwise return a final response when the requested work is complete; do not wait merely because IOA is connected.
Recover history when needed: ioa read --all [--after <message-id>].`
