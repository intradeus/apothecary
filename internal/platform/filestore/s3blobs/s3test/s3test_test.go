package s3test

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Each test gets a bucket of its own: what one writes, another never lists.
func TestBucketsAreSeparate(t *testing.T) {
	ctx := context.Background()
	client := Client(t)
	a, b := Bucket(t), Bucket(t)
	if a == b {
		t.Fatalf("one bucket twice: %s", a)
	}
	if _, err := client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(a), Key: aws.String("k"), Body: strings.NewReader("x"),
	}); err != nil {
		t.Fatal(err)
	}
	for bucket, want := range map[string]int32{a: 1, b: 0} {
		out, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket)})
		if err != nil {
			t.Fatal(err)
		}
		if aws.ToInt32(out.KeyCount) != want {
			t.Errorf("%s lists %d keys, want %d", bucket, aws.ToInt32(out.KeyCount), want)
		}
	}
}
