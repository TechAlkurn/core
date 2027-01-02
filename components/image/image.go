package image

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"

	"github.com/TechAlkurn/core/config"
	"github.com/TechAlkurn/core/lib"
	"github.com/disintegration/imaging"
)

// Resizable reports whether resized copies are made for file, by extension.
func Resizable(file string) bool {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".png", ".jpg", ".jpeg", ".gif":
		return true
	}
	return false
}

// S3Sizes lists the resized copies stored in the bucket for each image,
// smallest first: THUMB_WIDTH x THUMB_HEIGHT and BANNER_WIDTH x BANNER_HEIGHT.
func S3Sizes() (sizes []image.Point) {
	for _, name := range []string{"THUMB", "BANNER"} {
		w, h := lib.ToInt(os.Getenv(name+"_WIDTH")), lib.ToInt(os.Getenv(name+"_HEIGHT"))
		if w > 0 && h > 0 {
			sizes = append(sizes, image.Pt(w, h))
		}
	}
	return sizes
}

// s3Thumb returns the smallest stored copy covering width x height, else the
// largest one, else the original.
func s3Thumb(file string, width, height int) string {
	sizes := S3Sizes()
	if !Resizable(file) || len(sizes) == 0 {
		return fmt.Sprintf("%s/%s", os.Getenv("S3_CDN_STORAGEPATH"), file)
	}
	best := sizes[len(sizes)-1]
	for _, size := range sizes {
		if size.X >= width && size.Y >= height {
			best = size
			break
		}
	}
	_, url := lib.ThumbS3(file, best.X, best.Y)
	return url
}

// Thumb returns the URL of a resized copy of file. Files on local disk are
// resized on demand; with S3 enabled, anything else is served from the bucket.
func Thumb(file string, width int, height int) string {
	original := file
	dir_cache := os.Getenv("DIR_CACHE")
	dir_storage := os.Getenv("DIR_STORAGE")
	cache_path := os.Getenv("CACHE_PATH")
	storage_path := os.Getenv("STORAGE_PATH")

	thumbs := strings.Split(file, ".")
	thumb := fmt.Sprintf("%s-%d-%d.%s", thumbs[0], width, height, thumbs[len(thumbs)-1])
	cache_thumb := fmt.Sprintf("%s/%s", dir_cache, thumb)
	image_thumb := fmt.Sprintf("%s/%s", cache_path, thumb)
	org_image_thumb := fmt.Sprintf("%s/%s", storage_path, file)
	file = fmt.Sprintf("%s/%s", dir_storage, file)

	if lib.FileIsNotExist(file) {
		// Uploads live in per-character directories; a bare name is one of the
		// bundled defaults (default.png, ...), which are never in the bucket.
		if config.IsAwsS3 && strings.Contains(original, "/") {
			return s3Thumb(original, width, height)
		}
		thumbs = strings.Split("default.png", ".")
		thumb = fmt.Sprintf("%s-%d-%d.%s", thumbs[0], width, height, thumbs[len(thumbs)-1])
		cache_thumb = fmt.Sprintf("%s/%s", dir_cache, thumb)
		image_thumb = fmt.Sprintf("%s/%s", cache_path, thumb)
		org_image_thumb = fmt.Sprintf("%s/%s", storage_path, file)
		file = fmt.Sprintf("%s/%s", dir_storage, "default.png")
	}

	dir := filepath.Dir(cache_thumb)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		err = os.MkdirAll(dir, 0o755)
		if err != nil {
			// log.Fatal(err)
			return org_image_thumb
		}
	}

	if lib.FileIsExist(cache_thumb) {
		return image_thumb
	}
	img, err := imaging.Open(file, imaging.AutoOrientation(true))
	if err != nil {
		// log.Fatal(err)
		return org_image_thumb
	}

	// Fit scales the image down to fit within width x height, preserving
	// aspect ratio. No cropping — the full image is always visible.
	thumbnail := imaging.Fit(img, width, height, imaging.CatmullRom)
	// Center the fitted image on a transparent canvas of the requested size
	// so the output dimensions stay consistent.
	dst := imaging.New(width, height, color.NRGBA{0, 0, 0, 0})
	offset := image.Pt((width-thumbnail.Bounds().Dx())/2, (height-thumbnail.Bounds().Dy())/2)
	dst = imaging.Paste(dst, thumbnail, offset)

	err = imaging.Save(dst, cache_thumb)
	if err != nil {
		// log.Fatal(err)
		return org_image_thumb
	}
	return image_thumb
}
