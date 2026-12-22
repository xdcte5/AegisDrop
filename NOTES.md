# Design notes

## Decisions

**Files go straight to S3.** The server only signs URLs, so its peak memory was about the same for 1 MiB and 200 MiB files (see below). The cost is that it cannot see whether a download finished.

**The upload URL is signed with the size and `If-None-Match: *`.** LocalStack rejects a different size (403) and a second write (412). Commit checks the stored size again with `HeadObject`.

**The download limit is one conditional update** (`claimDownload` in `backend/vaults.go`). A read followed by a write would let two callers take the last use. The handler does read first, but only to avoid unnecessary bcrypt work.

**The URL is signed before the use is counted.** If signing fails, no use is lost. The URL is returned only if the update succeeds.

**Vault updates are not retried.** If only the reply was lost, the update has already happened, and an SDK retry would count a second use. The cost is that a brief network error or throttling also fails the request. Commit can be repeated safely: an active vault returns the same link and expiry.

**There are two expiry times.** A pending vault has an hour to be committed, so a 500 MiB upload needs about 1.2 Mbit/s. The chosen lifetime starts at commit. Viewing, committing and downloading all check `expires_at`, because DynamoDB TTL can take days to delete an item. Lifetimes stop at 6 days, below the 7-day S3 lifecycle rule.

**Revoke closes the vault, then deletes the file.** If the delete fails, the link is already dead and the request can be repeated. A file uploaded after that, with a still-valid URL, waits for the lifecycle rule.

**Passphrase attempts are counted before bcrypt runs,** so parallel guesses cannot pass the limit of 5 a minute per vault. A correct passphrase clears the count, but only once bcrypt finishes, so correct requests in parallel can also hit the limit. Several servers would need a shared counter.

**The Go server also serves the pages.** One origin means no CORS on the API and one container to run.

**LocalStack is pinned to 4.9,** which runs without an account or token. It does not replace a check on real AWS.

**The S3 key is `uploads/<vault_id>`, without the file name.** Names need no sanitising, and are sent back through `Content-Disposition`.

## Measured

On one Linux desktop with LocalStack, on 2026-12-23:

| Check | Result |
| :--- | :--- |
| 50 concurrent requests, limit 1 | 1 `200`, 49 `410` |
| 50 concurrent requests, limit 10 | 10 `200`, 40 `410` |
| The same test with the limit removed from the condition | Fails |
| 20 parallel wrong passphrases | 5 `403`, 15 `429` |
| 10 parallel correct passphrases, limit 10 | 5 `200`, 5 `429` |
| Server peak memory, 8 concurrent 1 MiB uploads, two runs | 17.2 and 19.8 MiB |
| Server peak memory, 8 concurrent 200 MiB uploads, two runs | 17.3 and 19.7 MiB |

The race test also calls the update directly, without the handler's early check, with the same split.

The pages were checked in Chromium with a temporary script: upload, wrong key, wrong passphrase, download, used-up link, unknown link and revoke.

## Not verified

- Anything on real AWS: signed headers, CORS, IAM, TTL and lifecycle deletion. The AWS docs say `HeadObject` returns 403 for a missing key without `s3:ListBucket`. LocalStack returns 404, so that path is untested.
- `terraform apply` with the locked provider, 6.75.0. It validates, but fails on LocalStack 4.9, which lacks the S3 Control call used to read bucket tags. The wait for the DynamoDB table also never finished. The same files applied there with provider 6.0.0. The lock stays on 6.75.0, because production should not be held back by an emulator.
- An upload that takes longer than the 5-minute life of its URL.
- Deleting the file only after the vault is revoked. No test fails if the order is swapped.
- The CI workflow on GitHub.
