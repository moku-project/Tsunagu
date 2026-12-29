package image

import (
	"path/filepath"
	"strings"
)

// The image formats the server writes and serves; the first extension listed for a type is the one written.
var formats = []struct{ ext, mime string }{
	{".jpg", "image/jpeg"},
	{".jpeg", "image/jpeg"},
	{".png", "image/png"},
	{".webp", "image/webp"},
	{".gif", "image/gif"},
	{".avif", "image/avif"},
	{".bmp", "image/bmp"},
}

func ExtFromContentType(ct string) string {
	for _, f := range formats {
		if strings.Contains(ct, strings.TrimPrefix(f.mime, "image/")) {
			return f.ext
		}
	}
	return ".jpg"
}

func ContentTypeFromName(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	for _, f := range formats {
		if f.ext == ext {
			return f.mime
		}
	}
	return "image/jpeg"
}

func IsImageName(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	for _, f := range formats {
		if f.ext == ext {
			return true
		}
	}
	return false
}
