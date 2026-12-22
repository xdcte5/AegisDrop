# AegisDrop

A small file vault. You upload a file and get a link that stops working after a set time or number of uses. A link can also have a passphrase, and you can revoke it.

```text
browser ── create, commit, download, revoke ──► Go server ──► DynamoDB (vault state)
   │                                                │
   └──────── file bytes, presigned URLs ────────► S3 ◄── size check, delete
```

1. The server records a `PENDING` vault and returns a presigned S3 upload URL.
2. The browser sends the file straight to S3.
3. Commit checks the stored size, makes the vault `ACTIVE` and returns the share link.
4. Each download request takes one use and returns a presigned URL that works for 60 seconds.

## Run it

You need Docker. This uses LocalStack, not a real AWS account.

```sh
cp .env.example .env      # then set UPLOADER_API_KEY
docker compose up --build --wait
```

Open http://localhost:8080 and enter the same API key in the upload form.

Tests need Go 1.27 and the emulator:

```sh
docker compose up -d --wait aws
cd backend && go test -race ./...
```

For frontend work, keep the stack running and use `npm install && npm run dev` in `frontend/`.

## Use real AWS

`infra/` creates the bucket, the table and an IAM policy. It does not deploy the server.

```sh
cd infra && terraform init
terraform apply -var bucket_name=NAME -var frontend_origin=https://YOUR_HOST
```

Run the image with `BUCKET`, `TABLE`, `AWS_REGION`, `PUBLIC_URL`, `UPLOADER_API_KEY` and AWS credentials that have the policy. Put it behind HTTPS.

## Trade-offs

- **The limit counts issued links, not downloads.** A presigned URL can be reused or passed on for 60 seconds. Counting real downloads would mean sending every file through the server.
- **The limit holds under concurrency** because DynamoDB checks and increments the counter in one conditional update.
- **There is one uploader key and no accounts.** Anyone with the key can revoke any vault whose ID they know.

[NOTES.md](NOTES.md) has the reasoning and the measurements.

## Known limits

- Not yet run against real AWS. Signed headers, CORS and IAM were only tested on LocalStack, which does not enforce IAM here.
- The CI workflow passes a linter but has never run on GitHub.
- Passphrase attempts are limited in memory: per server process, and reset on restart. Someone with the link can lock others out for a minute at a time by guessing wrong.
- The file name and size are visible to anyone with the link, before the passphrase.
- The upload page can revoke only the link it has just created. After that, use `curl -X DELETE -H "Authorization: Bearer $KEY" HOST/api/v1/vaults/ID`.
- Revoking does not cut off a download already in progress.
- Files are limited to 500 MiB. They are not scanned or end-to-end encrypted.
