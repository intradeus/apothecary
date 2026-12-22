package config

import (
	"strings"
	"testing"
)

// The backend follows the bucket unless named; the S3 settings are read
// whichever backend serves, and every malformed one refuses to boot naming
// its variable and never quoting the secret.
func TestBlobsConfig(t *testing.T) {
	const bucket = "APOTHECARY_BLOBS_S3_BUCKET"
	for _, c := range []struct {
		name string
		env  map[string]string
		want Blobs
		err  string
	}{
		{name: "nothing set: the volume", want: Blobs{Backend: BlobsFilesystem}},
		{name: "a bucket: s3", env: map[string]string{bucket: "files"},
			want: Blobs{Backend: BlobsS3, S3: S3Bucket{Bucket: "files"}}},
		{name: "every setting", env: map[string]string{
			bucket: "files", "APOTHECARY_BLOBS_S3_ENDPOINT": "http://rustfs:9000", "APOTHECARY_BLOBS_S3_REGION": "eu-west-3",
			"APOTHECARY_BLOBS_S3_PREFIX": "/prod/blobs/", "APOTHECARY_BLOBS_S3_PATH_STYLE": "on",
			"APOTHECARY_BLOBS_S3_ACCESS_KEY_ID": "id", "APOTHECARY_BLOBS_S3_SECRET_ACCESS_KEY": "hush",
		}, want: Blobs{Backend: BlobsS3, S3: S3Bucket{
			Endpoint: "http://rustfs:9000", Region: "eu-west-3", Bucket: "files", Prefix: "prod/blobs",
			PathStyle: true, AccessKeyID: "id", SecretAccessKey: "hush",
		}}},
		{name: "filesystem kept with a bucket", env: map[string]string{"APOTHECARY_BLOBS_BACKEND": "filesystem", bucket: "files"},
			want: Blobs{Backend: BlobsFilesystem, S3: S3Bucket{Bucket: "files"}}},
		{name: "s3 named", env: map[string]string{"APOTHECARY_BLOBS_BACKEND": "s3", bucket: "files", "APOTHECARY_BLOBS_S3_PATH_STYLE": "off"},
			want: Blobs{Backend: BlobsS3, S3: S3Bucket{Bucket: "files"}}},
		{name: "s3 without a bucket", env: map[string]string{"APOTHECARY_BLOBS_BACKEND": "s3"},
			err: "APOTHECARY_BLOBS_BACKEND=s3 needs APOTHECARY_BLOBS_S3_BUCKET"},
		{name: "another backend", env: map[string]string{"APOTHECARY_BLOBS_BACKEND": "gcs"},
			err: `APOTHECARY_BLOBS_BACKEND must be filesystem or s3, got "gcs"`},
		{name: "half a key pair", env: map[string]string{bucket: "files", "APOTHECARY_BLOBS_S3_SECRET_ACCESS_KEY": "hush"},
			err: "go together"},
		{name: "the other half", env: map[string]string{bucket: "files", "APOTHECARY_BLOBS_S3_ACCESS_KEY_ID": "id"},
			err: "go together"},
		{name: "an endpoint without a scheme", env: map[string]string{"APOTHECARY_BLOBS_S3_ENDPOINT": "rustfs:9000"},
			err: "APOTHECARY_BLOBS_S3_ENDPOINT must be an http(s) URL"},
		{name: "a prefix climbing out", env: map[string]string{"APOTHECARY_BLOBS_S3_PREFIX": "a/../b"},
			err: "APOTHECARY_BLOBS_S3_PREFIX must be path segments"},
		{name: "an empty prefix segment", env: map[string]string{"APOTHECARY_BLOBS_S3_PREFIX": "a//b"},
			err: "APOTHECARY_BLOBS_S3_PREFIX must be path segments"},
		{name: "a dot segment", env: map[string]string{"APOTHECARY_BLOBS_S3_PREFIX": "./a"},
			err: "APOTHECARY_BLOBS_S3_PREFIX must be path segments"},
		{name: "path style yes", env: map[string]string{"APOTHECARY_BLOBS_S3_PATH_STYLE": "yes"},
			err: `APOTHECARY_BLOBS_S3_PATH_STYLE must be on or off, got "yes"`},
		{name: "a cap past one PUT", env: map[string]string{bucket: "files", "APOTHECARY_SNAPSHOT_MAX_BYTES": "6000000000"},
			err: "at most 5 GiB"},
		{name: "a large cap on the volume", env: map[string]string{"APOTHECARY_UPLOAD_MAX_BYTES": "6000000000"},
			want: Blobs{Backend: BlobsFilesystem}},
	} {
		t.Run(c.name, func(t *testing.T) {
			clearEnv(t)
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			b, err := FromEnv()
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) || strings.Contains(err.Error(), "hush") {
					t.Errorf("err = %v, want one saying %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if b.Blobs != c.want {
				t.Errorf("blobs = %+v, want %+v", b.Blobs, c.want)
			}
		})
	}
}
