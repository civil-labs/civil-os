package objectstore

import (
	"context"
	"encoding/base64"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"gocloud.dev/blob"
)

// s3Signer signs through gocloud's SignedURL, setting what the presigned
// URL binds in BeforeSign (plan step 2.1): the content type and length as
// signed headers, and the checksum in the signed query string.
type s3Signer struct {
	bucket *blob.Bucket
}

// s3Checksums sets each algorithm's checksum field on a PutObjectInput. An
// algorithm S3 can't check is left to record's own check.
var s3Checksums = map[Algorithm]func(*s3.PutObjectInput, []byte){
	SHA256: func(in *s3.PutObjectInput, v []byte) {
		in.ChecksumSHA256 = aws.String(base64.StdEncoding.EncodeToString(v))
	},
}

func (s s3Signer) signPut(ctx context.Context, key string, p putParams) (SignedRequest, error) {
	before := func(as func(any) bool) error {
		var in *s3.PutObjectInput
		if !as(&in) {
			return newError(connect.CodeInternal, "s3: BeforeSign got no PutObjectInput")
		}
		in.ContentType = aws.String(p.contentType)
		in.ContentLength = aws.Int64(p.size)
		if set, ok := s3Checksums[p.checksum.Algorithm]; ok {
			set(in, p.checksum.Value)
		}
		return nil
	}
	return s.sign(ctx, key, http.MethodPut, p.lifetime, before, map[string]string{
		// Content-Length is the body's length, which clients set themselves
		// (browsers refuse to let scripts set it). The checksum is in the URL.
		"Content-Type": p.contentType,
	})
}

func (s s3Signer) signGet(ctx context.Context, key string, p getParams) (SignedRequest, error) {
	var before func(func(any) bool) error
	if p.fileName != "" {
		before = func(as func(any) bool) error {
			var in *s3.GetObjectInput
			if !as(&in) {
				return newError(connect.CodeInternal, "s3: BeforeSign got no GetObjectInput")
			}
			in.ResponseContentDisposition = aws.String(contentDisposition(p.fileName))
			return nil
		}
	}
	return s.sign(ctx, key, http.MethodGet, p.lifetime, before, map[string]string{})
}

func (s s3Signer) sign(ctx context.Context, key, method string, lifetime time.Duration, before func(func(any) bool) error, headers map[string]string) (SignedRequest, error) {
	u, err := s.bucket.SignedURL(ctx, key, &blob.SignedURLOptions{
		Method:     method,
		Expiry:     lifetime,
		BeforeSign: before,
	})
	if err != nil {
		return SignedRequest{}, wrapError(connect.CodeInternal, err, "sign %s for %s", method, key)
	}
	return SignedRequest{URL: u, Method: method, Headers: headers}, nil
}

func (s3Signer) readIfMatch(etag string) func(func(any) bool) error {
	return func(as func(any) bool) error {
		var in *s3.GetObjectInput
		if !as(&in) {
			return newError(connect.CodeInternal, "s3: BeforeRead got no GetObjectInput")
		}
		in.IfMatch = aws.String(etag)
		return nil
	}
}

func (s3Signer) copyIfMatch(etag string) func(func(any) bool) error {
	return func(as func(any) bool) error {
		var in *s3.CopyObjectInput
		if !as(&in) {
			return newError(connect.CodeInternal, "s3: BeforeCopy got no CopyObjectInput")
		}
		in.CopySourceIfMatch = aws.String(etag)
		return nil
	}
}
