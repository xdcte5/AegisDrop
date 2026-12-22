#!/bin/sh
# Runs inside LocalStack at startup. Keep in step with infra/*.tf.
set -eu

awslocal s3api create-bucket --bucket aegisdrop \
  --create-bucket-configuration LocationConstraint="$AWS_DEFAULT_REGION"
awslocal s3api put-bucket-cors --bucket aegisdrop --cors-configuration '{"CORSRules":[{
  "AllowedOrigins":["http://localhost:8080","http://localhost:5173"],
  "AllowedMethods":["PUT"],
  "AllowedHeaders":["content-type","if-none-match"]}]}'

awslocal dynamodb create-table --table-name aegisdrop_vaults \
  --billing-mode PAY_PER_REQUEST \
  --attribute-definitions AttributeName=vault_id,AttributeType=S \
  --key-schema AttributeName=vault_id,KeyType=HASH
awslocal dynamodb update-time-to-live --table-name aegisdrop_vaults \
  --time-to-live-specification Enabled=true,AttributeName=expires_at
