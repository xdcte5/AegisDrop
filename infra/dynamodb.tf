resource "aws_dynamodb_table" "vaults" {
  name         = "aegisdrop_vaults"
  billing_mode = "PAY_PER_REQUEST"
  hash_key     = "vault_id"

  attribute {
    name = "vault_id"
    type = "S"
  }

  ttl {
    attribute_name = "expires_at"
    enabled        = true
  }
}
