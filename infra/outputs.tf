output "bucket" {
  value = aws_s3_bucket.files.bucket
}

output "table" {
  value = aws_dynamodb_table.vaults.name
}

output "region" {
  value = var.region
}

output "server_policy_arn" {
  value = aws_iam_policy.server.arn
}
