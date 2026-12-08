package aiops

import "errors"

// MaxNonTerminalOutboxPerTenant bounds how many in-flight (pending,
// sending, retry, unknown) outbox records one tenant may hold before
// new proposals are rejected. It is the enqueue-side counterpart of the
// terminal cleanup: cleanup reclaims delivered/failed history, the quota
// stops a single tenant from piling up undeliverable work. The value
// matches the outbox list projection limit (100 records x 1 MiB), so a
// tenant cannot hold more undelivered payload than a single status read.
const MaxNonTerminalOutboxPerTenant = 100

var ErrOutboxQuotaExceeded = errors.New("outbox per-tenant quota exceeded")
