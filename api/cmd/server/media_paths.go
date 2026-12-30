package main

import (
	"fmt"
	"mime"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// media_paths.go computes and validates human-readable storage keys for unencrypted
// (direct file) backups while keeping encryption-mode UUID object keys untouched.

func isPlaintextObjectKey(key string) bool {
	if key == "" || len(key) > 512 || strings.HasSuffix(key, "/") {
		return false
	}
	if !strings.HasPrefix(key, "Photos/") && !strings.HasPrefix(key, ".fusion-thumbs/") {
		return false
	}
	if strings.ContainsAny(key, "\\:\x00") {
		return false
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func shortAssetID(assetID string) string {
	clean := strings.ReplaceAll(assetID, "-", "")
	if len(clean) >= 8 {
		return clean[:8]
	}
	if clean != "" {
		return clean
	}
	return "copy"
}

func extForMime(mimeType string) string {
	m := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
	switch m {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/heic":
		return ".heic"
	case "image/heif":
		return ".heif"
	case "image/avif":
		return ".avif"
	case "image/x-adobe-dng", "image/dng":
		return ".dng"
	case "video/mp4":
		return ".mp4"
	case "video/quicktime":
		return ".mov"
	case "video/3gpp":
		return ".3gp"
	case "video/webm":
		return ".webm"
	}
	if exts, err := mime.ExtensionsByType(m); err == nil && len(exts) > 0 {
		return exts[0]
	}
	return ".bin"
}

func contentTypeForKey(key string) string {
	ext := strings.ToLower(filepath.Ext(key))
	switch ext {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".heic":
		return "image/heic"
	case ".heif":
		return "image/heif"
	case ".avif":
		return "image/avif"
	case ".dng":
		return "image/x-adobe-dng"
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".3gp":
		return "video/3gpp"
	case ".webm":
		return "video/webm"
	}
	if ext != "" {
		if t := mime.TypeByExtension(ext); t != "" {
			return t
		}
	}
	return "application/octet-stream"
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return strings.TrimRight(s[:maxBytes], " .")
}

func sanitizeMediaFilename(rawName, mimeType, assetID string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(rawName), "\\", "/")
	base := path.Base(norm)
	if base == "." || base == ".." || base == "/" {
		base = ""
	}
	var b strings.Builder
	b.Grow(len(base))
	for _, r := range base {
		switch {
		case r < 0x20 || r == 0x7f:
			continue
		case strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.TrimLeft(b.String(), ". ")
	cleaned = strings.TrimRight(cleaned, ". ")
	if cleaned == "" {
		return "photo-" + shortAssetID(assetID) + extForMime(mimeType)
	}
	ext := path.Ext(cleaned)
	if ext == "" || len(ext) > 10 || ext == "." {
		ext = extForMime(mimeType)
		cleaned += ext
	} else {
		cleaned = strings.TrimSuffix(cleaned, ext) + strings.ToLower(ext)
	}
	stem := strings.TrimSuffix(cleaned, path.Ext(cleaned))
	stem = strings.TrimRight(stem, ". ")
	if stem == "" {
		stem = "photo-" + shortAssetID(assetID)
	}
	stem = truncateUTF8(stem, 96)
	if stem == "" {
		stem = "photo-" + shortAssetID(assetID)
	}
	return stem + path.Ext(cleaned)
}

func dateSubdir(capturedAt string) string {
	raw := strings.TrimSpace(capturedAt)
	if raw == "" {
		return "Undated"
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05Z07:00",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006:01:02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			lt := t.In(time.Local)
			if lt.Year() >= 1970 && lt.Year() <= 2100 {
				return fmt.Sprintf("%04d/%04d-%02d", lt.Year(), lt.Year(), int(lt.Month()))
			}
		}
	}
	return "Undated"
}

func withFilenameSuffix(key, suffix string) string {
	dir := path.Dir(key)
	base := path.Base(key)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	return path.Join(dir, fmt.Sprintf("%s-%s%s", stem, suffix, ext))
}

// buildPlaintextKeys picks collision-free, human-readable relative paths for an
// unencrypted upload: originals live in Photos/YYYY/YYYY-MM/<filename>, while web
// display derivatives sit under hidden .fusion-thumbs/ so file explorers stay clean.
func buildPlaintextKeys(assetID string, req uploadItemReq, isTaken func(string) bool) map[string]string {
	keys := make(map[string]string, 4)
	shortID := shortAssetID(assetID)
	dir := "Photos/" + dateSubdir(req.CapturedAt)
	name := sanitizeMediaFilename(req.FileName, req.MimeType, assetID)

	pickUnique := func(candidate string) string {
		if !isTaken(candidate) {
			return candidate
		}
		withID := withFilenameSuffix(candidate, shortID)
		if !isTaken(withID) {
			return withID
		}
		for i := 1; i < 1000; i++ {
			next := withFilenameSuffix(candidate, fmt.Sprintf("%s-%d", shortID, i))
			if !isTaken(next) {
				return next
			}
		}
		return withFilenameSuffix(candidate, assetID)
	}

	origKey := pickUnique(path.Join(dir, name))
	keys["original"] = origKey

	if req.EncryptedSizes["original_motion"] > 0 {
		origBase := strings.TrimSuffix(origKey, path.Ext(origKey))
		keys["original_motion"] = pickUnique(origBase + ".mov")
	}
	if req.EncryptedSizes["preview"] > 0 {
		keys["preview"] = path.Join(".fusion-thumbs", assetID, "preview.jpg")
	}
	if req.EncryptedSizes["thumbnail"] > 0 {
		keys["thumbnail"] = path.Join(".fusion-thumbs", assetID, "thumbnail.jpg")
	}
	return keys
}
