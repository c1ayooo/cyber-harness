package proxy

// leasePassword rides beside the route token in the egress URL's userinfo.
// The gate reads the username only; the password exists for the clients.
// proxyclient (the scan pipeline) sends no Proxy-Authorization for a
// username-only userinfo, and Python's stdlib urllib — the HTTP client every
// model-written script reaches for first — sends none unless both halves of
// the pair are non-empty. An empty password therefore cleared the scan
// pipeline and still left urllib at 407 (found by cmd/harness's OrderLab
// smoke test, which runs `dev.py status` through the agent's command
// channel). Any fixed filler serves: it is not a secret, the hub strips the
// header before forwarding, and it never identifies a lease by itself.
const leasePassword = "lease"
