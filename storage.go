package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type Storage struct {
	client *s3.Client
	bucket string // underlying s3Bucket, not the DogeCloud bucket name
}

func newStorage(cfg *Config) (*Storage, error) {
	t, err := getToken(cfg)
	if err != nil {
		return nil, err
	}
	var bucket, endpoint string
	for _, b := range t.Buckets {
		if b.Name == cfg.Bucket {
			bucket, endpoint = b.S3Bucket, b.S3Endpoint
		}
	}
	if bucket == "" {
		return nil, fmt.Errorf("bucket %q not found in token response", cfg.Bucket)
	}

	c := s3.New(s3.Options{
		Region: "automatic",
		Credentials: credentials.NewStaticCredentialsProvider(
			t.Credentials.AccessKeyID, t.Credentials.SecretAccessKey, t.Credentials.SessionToken),
		BaseEndpoint: aws.String(endpoint),
		// Newer SDK versions add CRC checksums by default, which S3-compatible backends may reject.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return &Storage{client: c, bucket: bucket}, nil
}

// FindByHash returns the existing key for prefix+hash with any extension, or "".
func (s *Storage) FindByHash(prefix, hash string) (string, error) {
	out, err := s.client.ListObjectsV2(context.Background(), &s3.ListObjectsV2Input{
		Bucket:  aws.String(s.bucket),
		Prefix:  aws.String(prefix + hash + "."),
		MaxKeys: aws.Int32(10),
	})
	if err != nil {
		return "", fmt.Errorf("list %s%s: %w", prefix, hash, err)
	}
	if len(out.Contents) == 0 {
		return "", nil
	}
	return aws.ToString(out.Contents[0].Key), nil
}

func (s *Storage) Exists(key string) (bool, error) {
	_, err := s.client.HeadObject(context.Background(), &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key),
	})
	if err == nil {
		return true, nil
	}
	var nf interface{ ErrorCode() string }
	if errors.As(err, &nf) && (nf.ErrorCode() == "NotFound" || nf.ErrorCode() == "NoSuchKey") {
		return false, nil
	}
	if strings.Contains(err.Error(), "StatusCode: 404") {
		return false, nil
	}
	return false, err
}

func (s *Storage) Put(key string, data []byte, contentType, srcName string) error {
	_, err := s.client.PutObject(context.Background(), &s3.PutObjectInput{
		Bucket:       aws.String(s.bucket),
		Key:          aws.String(key),
		Body:         bytes.NewReader(data),
		ContentType:  aws.String(contentType),
		CacheControl: aws.String("public, max-age=31536000, immutable"),
		Metadata:     map[string]string{"src": url.PathEscape(srcName)},
	})
	if err != nil {
		return fmt.Errorf("upload %s: %w", key, err)
	}
	return nil
}

func (s *Storage) Delete(key string) error {
	_, err := s.client.DeleteObject(context.Background(), &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("delete %s: %w", key, err)
	}
	return nil
}
