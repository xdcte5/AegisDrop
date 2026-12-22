# Attach this policy to whatever role runs the server.
resource "aws_iam_policy" "server" {
  name   = "aegisdrop-server"
  policy = data.aws_iam_policy_document.server.json
}

data "aws_iam_policy_document" "server" {
  # GetObject also covers HeadObject. Without ListBucket, HeadObject on a
  # missing key returns 403 instead of 404; the server handles both.
  statement {
    actions   = ["s3:PutObject", "s3:GetObject", "s3:DeleteObject"]
    resources = ["${aws_s3_bucket.files.arn}/uploads/*"]
  }

  statement {
    actions   = ["dynamodb:PutItem", "dynamodb:GetItem", "dynamodb:UpdateItem"]
    resources = [aws_dynamodb_table.vaults.arn]
  }
}
