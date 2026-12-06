# Yaseir: suspension extension deferred

The upstream enhancement in `dbccccb873d3ae2d5f5358aabf29e4a6ee38688c` is temporarily deferred. This branch keeps the prior suspension behavior and does not claim that suspension automatically stops cron jobs or Node/Python apps, locks database accounts, or terminates their connections. Operators must manage those resources separately until a reviewed and tested replacement is available. Normal Yaseir authorization and the earlier suspension mechanisms remain in place.

The deferral avoids automatically unlocking MariaDB accounts that were locked before suspension and avoids changing an unverified shared database identity. The upstream 000362 migration remains byte-for-byte present to preserve the upstream migration sequence; its additional columns are unused by the deferred behavior.

The SSO paths retain the suspended-owner checks and repeat them after locking the owner row. They refuse to provision a new sign-in account or unlock an existing one for a suspended owner. This does not revoke pre-existing database sessions or prove all other resources are disabled.

Revisit the upstream feature after its lock ownership, concurrent operations, partial failures, and recovery have been resolved and tested. Do not reapply the upstream commit blindly: evaluate any newer upstream fixes first.
