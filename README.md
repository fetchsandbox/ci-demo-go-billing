# Go billing verification

A Go net/http refund handler receives two requests for the same order. It must recover the same refund ID from the isolated Stripe twin. The test reads the twin state and stores its count in a real, disposable PostgreSQL database. The CLI then independently checks the local ledger and the recorded provider count. The small test fixture uses `psql` for database I/O.

Set `FS_DEMO_BROKEN=1` to key refunds by delivery instead of by order. A single local ledger entry then hides a duplicate twin effect. The action, API and npm version must be released before the public PR test.
