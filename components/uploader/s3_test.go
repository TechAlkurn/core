package uploader

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	mediaimage "github.com/TechAlkurn/core/components/image"
	"github.com/TechAlkurn/core/config"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// storeS3 must keep the original intact and store a copy behind every URL Thumb returns.
func TestStoreS3(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		objects[strings.TrimPrefix(r.URL.Path, "/bucket/")] = body
	}))
	defer srv.Close()

	oldClient, oldFlag := config.AwsS3, config.IsAwsS3
	defer func() { config.AwsS3, config.IsAwsS3 = oldClient, oldFlag }()
	config.IsAwsS3 = true
	config.AwsS3 = s3.New(s3.Options{
		Region: "us-east-1", BaseEndpoint: aws.String(srv.URL), UsePathStyle: true,
		Credentials:                credentials.NewStaticCredentialsProvider("k", "s", ""),
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
	})
	for k, v := range map[string]string{
		"S3_BUCKET": "bucket", "S3_CDN_ENDPOINT": "https://cdn.test", "S3_CDN_STORAGEPATH": "https://cdn.test/storage",
		"THUMB_WIDTH": "500", "THUMB_HEIGHT": "600", "BANNER_WIDTH": "1200", "BANNER_HEIGHT": "900",
		"DIR_STORAGE": t.TempDir(), "DIR_CACHE": t.TempDir(),
	} {
		t.Setenv(k, v)
	}
	var src bytes.Buffer
	if err := png.Encode(&src, image.NewRGBA(image.Rect(0, 0, 2000, 1000))); err != nil {
		t.Fatal(err)
	}
	up := &uploader{AwsS3: true}
	path, err := up.storeS3(context.Background(), "photo.PNG", "image/png", src.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(objects["storage/"+path], src.Bytes()) {
		t.Fatal("original was altered or not stored")
	}
	for _, c := range []struct{ w, h, wantW, wantH int }{
		{90, 90, 500, 250}, {500, 600, 500, 250}, {1170, 270, 1200, 600}, {1200, 900, 1200, 600},
	} {
		key := strings.TrimPrefix(mediaimage.Thumb(path, c.w, c.h), "https://cdn.test/")
		cfg, _, err := image.DecodeConfig(bytes.NewReader(objects[key]))
		if err != nil || cfg.Width != c.wantW || cfg.Height != c.wantH {
			t.Fatalf("%dx%d -> %s: %dx%d, %v", c.w, c.h, key, cfg.Width, cfg.Height, err)
		}
	}
	// Non-images, and files without an extension, store only the original.
	for _, name := range []string{"clip.mp4", "blob"} {
		before := len(objects)
		path, err := up.storeS3(context.Background(), name, "video/mp4", []byte("data"))
		if err != nil || len(objects) != before+1 {
			t.Fatalf("%s: %d new objects, %v", name, len(objects)-before, err)
		}
		if got := mediaimage.Thumb(path, 90, 90); got != "https://cdn.test/storage/"+path {
			t.Fatalf("%s: thumb %s", name, got)
		}
	}
}

func TestFormFiles(t *testing.T) {
	fh := []*multipart.FileHeader{{Filename: "a.png"}}
	for _, name := range []string{"file", "files", "file[]", "image"} {
		got, err := formFiles(&multipart.Form{File: map[string][]*multipart.FileHeader{name: fh}})
		if err != nil || len(got) != 1 {
			t.Fatalf("%s: %d files, %v", name, len(got), err)
		}
	}
	for _, form := range []*multipart.Form{{}, {Value: map[string][]string{"file": {"a.png"}}}} {
		_, err := formFiles(form)
		if err == nil || !strings.HasPrefix(err.Error(), "no files found: ") {
			t.Fatalf("unexpected error: %v", err)
		}
		t.Log(err)
	}
}
