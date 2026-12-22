package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const (
	uploadURLLifetime   = 5 * time.Minute
	downloadURLLifetime = time.Minute
)

var errNotUploaded = errors.New("file has not been uploaded")

type fileStore struct {
	s3     *s3.Client
	bucket string
}

func newFileStore(cfg aws.Config, bucket string) *fileStore {
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		// A custom endpoint means the local emulator, which has no
		// per-bucket hostnames.
		o.UsePathStyle = o.BaseEndpoint != nil
		// Otherwise the SDK presigns a checksum of the empty body it sees
		// here, not of the file the browser will send.
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
	})
	return &fileStore{s3: client, bucket: bucket}
}

func (f *fileStore) key(vaultID string) *string { return aws.String("uploads/" + vaultID) }

// uploadURL signs the exact size and If-None-Match, so S3 itself refuses a
// different size or a second write to the same key.
func (f *fileStore) uploadURL(ctx context.Context, vaultID string, size int64) (string, error) {
	req, err := s3.NewPresignClient(f.s3).PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:        &f.bucket,
		Key:           f.key(vaultID),
		ContentLength: &size,
		IfNoneMatch:   aws.String("*"),
	}, s3.WithPresignExpires(uploadURLLifetime))
	if err != nil {
		return "", fmt.Errorf("presign upload: %w", err)
	}
	return req.URL, nil
}

func (f *fileStore) downloadURL(ctx context.Context, vaultID, filename string) (string, error) {
	req, err := s3.NewPresignClient(f.s3).PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: &f.bucket,
		Key:    f.key(vaultID),
		// The uploader picks the stored type; never let a browser render it.
		ResponseContentType:        aws.String("application/octet-stream"),
		ResponseContentDisposition: aws.String(mime.FormatMediaType("attachment", map[string]string{"filename": filename})),
	}, s3.WithPresignExpires(downloadURLLifetime))
	if err != nil {
		return "", fmt.Errorf("presign download: %w", err)
	}
	return req.URL, nil
}

func (f *fileStore) size(ctx context.Context, vaultID string) (int64, error) {
	out, err := f.s3.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &f.bucket, Key: f.key(vaultID)})
	var resp *awshttp.ResponseError
	if errors.As(err, &resp) {
		switch resp.HTTPStatusCode() {
		case http.StatusNotFound:
			return 0, errNotUploaded
		case http.StatusForbidden:
			// Without s3:ListBucket, S3 answers 403 for a missing key. A real
			// permission problem looks the same, so leave a trace of it.
			slog.Warn("HeadObject returned 403; treating the file as not uploaded")
			return 0, errNotUploaded
		}
	}
	if err != nil {
		return 0, fmt.Errorf("head object: %w", err)
	}
	return aws.ToInt64(out.ContentLength), nil
}

func (f *fileStore) delete(ctx context.Context, vaultID string) error {
	_, err := f.s3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &f.bucket, Key: f.key(vaultID)})
	if err != nil {
		return fmt.Errorf("delete object: %w", err)
	}
	return nil
}
