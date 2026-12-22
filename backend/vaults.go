package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const (
	statusPending = "PENDING"
	statusActive  = "ACTIVE"
	statusRevoked = "REVOKED"
)

var (
	errNotFound = errors.New("vault not found")
	errGone     = errors.New("vault is expired, revoked or used up")
)

// vault is one DynamoDB item. ExpiresAt is also the table's TTL attribute, but
// TTL deletion can lag by days, so every read and update checks it as well.
type vault struct {
	ID             string `dynamodbav:"vault_id"`
	Filename       string `dynamodbav:"filename"`
	SizeBytes      int64  `dynamodbav:"size_bytes"`
	Status         string `dynamodbav:"status"`
	MaxDownloads   int    `dynamodbav:"max_downloads"`
	DownloadCount  int    `dynamodbav:"download_count"`
	PassphraseHash []byte `dynamodbav:"passphrase_hash,omitempty"`
	TTLSeconds     int64  `dynamodbav:"ttl_seconds"`
	ExpiresAt      int64  `dynamodbav:"expires_at"`
	CreatedAt      int64  `dynamodbav:"created_at"`
}

func (v vault) downloadable(now time.Time) bool {
	return v.Status == statusActive && v.ExpiresAt > now.Unix() && v.DownloadCount < v.MaxDownloads
}

type vaultStore struct {
	db    *dynamodb.Client
	table string
}

func newVaultStore(cfg aws.Config, table string) *vaultStore {
	return &vaultStore{db: dynamodb.NewFromConfig(cfg), table: table}
}

func (s *vaultStore) create(ctx context.Context, v vault) error {
	item, err := attributevalue.MarshalMap(v)
	if err != nil {
		return fmt.Errorf("marshal vault: %w", err)
	}
	_, err = s.db.PutItem(ctx, &dynamodb.PutItemInput{
		TableName:           &s.table,
		Item:                item,
		ConditionExpression: aws.String("attribute_not_exists(vault_id)"),
	})
	if err != nil {
		return fmt.Errorf("put vault: %w", err)
	}
	return nil
}

func (s *vaultStore) get(ctx context.Context, id string) (vault, error) {
	var v vault
	out, err := s.db.GetItem(ctx, &dynamodb.GetItemInput{
		TableName:      &s.table,
		Key:            vaultKey(id),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return v, fmt.Errorf("get vault: %w", err)
	}
	if out.Item == nil {
		return v, errNotFound
	}
	if err := attributevalue.UnmarshalMap(out.Item, &v); err != nil {
		return v, fmt.Errorf("unmarshal vault: %w", err)
	}
	return v, nil
}

// activate starts the vault's real lifetime. The condition stops a commit from
// reviving a vault that was revoked or timed out after it was read.
func (s *vaultStore) activate(ctx context.Context, id string, now time.Time, expiresAt int64) error {
	return s.update(ctx, id,
		"SET #status = :active, expires_at = :expires",
		"#status = :pending AND expires_at > :now",
		map[string]types.AttributeValue{
			":active":  str(statusActive),
			":pending": str(statusPending),
			":expires": num(expiresAt),
			":now":     num(now.Unix()),
		})
}

// claimDownload is the only place the download limit is enforced. DynamoDB
// evaluates the condition and the increment as one step, so concurrent callers
// cannot both take the last use.
func (s *vaultStore) claimDownload(ctx context.Context, id string, now time.Time) error {
	return s.update(ctx, id,
		"SET download_count = download_count + :one",
		"#status = :active AND download_count < max_downloads AND expires_at > :now",
		map[string]types.AttributeValue{
			":one":    num(1),
			":active": str(statusActive),
			":now":    num(now.Unix()),
		})
}

func (s *vaultStore) revoke(ctx context.Context, id string) error {
	return s.update(ctx, id,
		"SET #status = :revoked",
		"attribute_exists(#status)",
		map[string]types.AttributeValue{":revoked": str(statusRevoked)})
}

// update returns errNotFound or errGone when the condition fails. "status" is a
// DynamoDB reserved word, so every expression refers to it as #status.
func (s *vaultStore) update(ctx context.Context, id, set, condition string, values map[string]types.AttributeValue) error {
	_, err := s.db.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:                           &s.table,
		Key:                                 vaultKey(id),
		UpdateExpression:                    &set,
		ConditionExpression:                 &condition,
		ExpressionAttributeNames:            map[string]string{"#status": "status"},
		ExpressionAttributeValues:           values,
		ReturnValuesOnConditionCheckFailure: types.ReturnValuesOnConditionCheckFailureAllOld,
	}, func(o *dynamodb.Options) {
		// If only the response was lost, the update has already happened. An
		// SDK retry would count a second download.
		o.Retryer = aws.NopRetryer{}
	})
	var failed *types.ConditionalCheckFailedException
	if errors.As(err, &failed) {
		if len(failed.Item) == 0 {
			return errNotFound
		}
		return errGone
	}
	if err != nil {
		return fmt.Errorf("update vault: %w", err)
	}
	return nil
}

func vaultKey(id string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{"vault_id": str(id)}
}

func str(s string) types.AttributeValue { return &types.AttributeValueMemberS{Value: s} }

func num(n int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(n, 10)}
}
