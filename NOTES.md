# Design notes

## Decisions

**Files go straight to S3.** The server only signs URLs, so its memory use does not depend on file size. The cost is that it cannot see whether a download finished.

**The upload URL is signed with the size and `If-None-Match: *`.** S3 rejects a different size (403) or a second write (412). Commit checks the stored size again with `HeadObject`. SDK checksums are switched to "when required", because the default would sign a checksum of the empty body the server sees.

**The download limit is one conditional update** (`claimDownload` in `backend/vaults.go`). A read followed by a write would let two callers take the last use. The handler does read first, but only to avoid unnecessary bcrypt work.

**The URL is signed before the use is counted.** If signing fails, no use is lost. The URL is returned only if the update succeeds.

**There are two expiry times.** A pending vault has 15 minutes to be committed. The chosen lifetime starts at commit. Every request checks `expires_at`, because DynamoDB TTL deletes late. Lifetimes stop at 6 days, below the 7-day S3 lifecycle rule.

**Revoke closes the vault, then deletes the file.** If the delete fails, the link is already dead and the request can be repeated. If someone uploads again with a still-valid URL, the lifecycle rule removes the file.

**Passphrase attempts are counted before bcrypt runs,** so parallel guesses cannot pass the limit of 5 a minute per vault. A correct passphrase clears the count. Several servers would need a shared counter.

**The Go server also serves the pages.** One origin means no CORS on the API and one container to run.

**LocalStack is pinned to 4.9,** which runs without an account or token. It is no longer updated, so real AWS remains the final check.

## Changes from the blueprint

- The backend is one flat package, using the standard library router.
- The S3 key is `uploads/<vault_id>`, without the file name. This removes the need to sanitise names or store `s3_key`. The name is sent through `Content-Disposition`.
- The base images are Go 1.27 and Node 26.

## Measured

On one Linux desktop with LocalStack, on 2026-12-23:

| Check | Result |
| :--- | :--- |
| 50 concurrent requests, limit 1 | 1 `200`, 49 `410` |
| 50 concurrent requests, limit 10 | 10 `200`, 40 `410` |
| The same test with the limit removed from the condition | Fails: 20 `200` for limit 1 |
| 20 parallel wrong passphrases | 5 `403`, 15 `429` |
| Server peak memory, before and after 8 concurrent 200 MiB uploads | 11.4 MiB, then 17.9 MiB |

The race test also calls the update directly, without the handler's early check, with the same split.

The pages were checked in Chromium with a temporary script: upload, wrong key, wrong passphrase, download, used-up link, unknown link and revoke.

## Not verified

- Anything on real AWS, including the 403 that `HeadObject` should return for a missing key without `s3:ListBucket`.
- `terraform apply` with the locked provider version. It fails on LocalStack 4.9, which lacks an API that version calls. The same files applied cleanly there with provider 6.0.0.
- The CI workflow on GitHub.
