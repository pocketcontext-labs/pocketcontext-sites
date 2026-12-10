package sitesruntime

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	_ "golang.org/x/image/webp"
)

const assetBackendStoreKey = "sites.asset.remote.backend"

// AssetRemoteBackend mirrors content-addressed site blobs to S3 on Drop.
type AssetRemoteBackend interface {
	Put(ctx context.Context, sha256Hex string, data []byte) error
	Get(ctx context.Context, sha256Hex string) ([]byte, error)
}

func SetAssetRemoteBackend(app core.App, b AssetRemoteBackend) {
	app.Store().Set(assetBackendStoreKey, b)
}

func getAssetRemoteBackend(app core.App) AssetRemoteBackend {
	b, _ := app.Store().Get(assetBackendStoreKey).(AssetRemoteBackend)
	return b
}

func blobLocalPath(projectDir, shaHex string) string {
	return filepath.Join(projectDir, "storage", "sites-blobs", shaHex[:2], shaHex)
}

// storeBlob writes a content-addressed blob to local disk, replicates to S3 if configured,
// and upserts its metadata row in site_blobs.
func storeBlob(ctx context.Context, app core.App, projectDir, contentType string, data []byte) (string, error) {
	if int64(len(data)) > MaxSingleFileBytes {
		return "", badRequest(fmt.Sprintf("File exceeds maximum allowed size (%d MiB).", MaxSingleFileBytes>>20))
	}
	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])

	localPath := blobLocalPath(projectDir, shaHex)
	if _, err := os.Stat(localPath); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(localPath), 0700); err != nil {
			return "", fmt.Errorf("prepare blob dir: %w", err)
		}
		tmpPath := localPath + ".tmp"
		if err := os.WriteFile(tmpPath, data, 0600); err != nil {
			return "", fmt.Errorf("write blob: %w", err)
		}
		if err := os.Rename(tmpPath, localPath); err != nil {
			_ = os.Remove(tmpPath)
			return "", fmt.Errorf("commit blob: %w", err)
		}
	}

	s3Synced := false
	if remote := getAssetRemoteBackend(app); remote != nil {
		if err := remote.Put(ctx, shaHex, data); err != nil {
			return "", fmt.Errorf("replicate blob to S3: %w", err)
		}
		s3Synced = true
	}

	now := utcNowRFC3339()
	rec, err := app.FindFirstRecordByData("site_blobs", "sha256", shaHex)
	if err == nil {
		rec.Set("local_present", true)
		if s3Synced {
			rec.Set("s3_synced", true)
		}
		rec.Set("last_accessed_at", now)
		if contentType != "" && rec.GetString("content_type") == "" {
			rec.Set("content_type", contentType)
		}
		_ = app.Save(rec)
		return shaHex, nil
	}

	col, err := app.FindCachedCollectionByNameOrId("site_blobs")
	if err != nil {
		return "", err
	}
	rec = core.NewRecord(col)
	rec.Set("sha256", shaHex)
	rec.Set("size_bytes", len(data))
	rec.Set("content_type", contentType)
	rec.Set("local_present", true)
	rec.Set("s3_synced", s3Synced)
	rec.Set("last_accessed_at", now)
	if err := app.Save(rec); err != nil {
		return "", err
	}
	return shaHex, nil
}

// loadBlob reads a blob from local NVMe, lazily hydrating from s3_replica (with SHA-256 verification) if missing locally.
func loadBlob(ctx context.Context, app core.App, projectDir, shaHex string) ([]byte, error) {
	if !sha256Pattern.MatchString(shaHex) {
		return nil, notFound("Blob not found.")
	}
	localPath := blobLocalPath(projectDir, shaHex)
	if data, err := os.ReadFile(localPath); err == nil {
		return data, nil
	}
	remote := getAssetRemoteBackend(app)
	if remote == nil {
		return nil, notFound("Blob missing from local storage.")
	}
	data, err := remote.Get(ctx, shaHex)
	if err != nil {
		return nil, notFound("Blob could not be hydrated from replica.")
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != shaHex {
		return nil, fmt.Errorf("blob integrity mismatch for %s", shaHex)
	}
	if err := os.MkdirAll(filepath.Dir(localPath), 0700); err == nil {
		tmp := localPath + ".hydrate"
		if os.WriteFile(tmp, data, 0600) == nil {
			_ = os.Rename(tmp, localPath)
		}
	}
	if rec, err := app.FindFirstRecordByData("site_blobs", "sha256", shaHex); err == nil {
		rec.Set("local_present", true)
		rec.Set("last_accessed_at", utcNowRFC3339())
		_ = app.Save(rec)
	}
	return data, nil
}

// maybeEvictInactiveBlobs keeps local NVMe blob storage under MaxLocalBlobCache by evicting
// LRU blobs that are synced to S3 and not referenced by active_release_id or active site_media.
func maybeEvictInactiveBlobs(app core.App, projectDir string) {
	if getAssetRemoteBackend(app) == nil {
		return
	}
	recs, err := app.FindRecordsByFilter("site_blobs", "local_present = true", "last_accessed_at", 5000, 0)
	if err != nil {
		return
	}
	var total int64
	for _, r := range recs {
		total += int64(r.GetInt("size_bytes"))
	}
	if total <= MaxLocalBlobCache {
		return
	}
	pinned := map[string]bool{}
	settings := getSettings(app)
	if settings.ActiveReleaseID != "" {
		if files, err := app.FindRecordsByFilter("site_files", "release_id = {:r}", "", 5000, 0, dbx.Params{"r": settings.ActiveReleaseID}); err == nil {
			for _, f := range files {
				pinned[f.GetString("sha256")] = true
			}
		}
	}
	if media, err := app.FindRecordsByFilter("site_media", "archived_at = ''", "", 5000, 0); err == nil {
		for _, m := range media {
			pinned[m.GetString("sha256")] = true
		}
	}
	for _, r := range recs {
		if total <= MaxLocalBlobCache*8/10 {
			break
		}
		shaHex := r.GetString("sha256")
		if pinned[shaHex] || !r.GetBool("s3_synced") {
			continue
		}
		if err := os.Remove(blobLocalPath(projectDir, shaHex)); err == nil || os.IsNotExist(err) {
			r.Set("local_present", false)
			_ = app.Save(r)
			total -= int64(r.GetInt("size_bytes"))
		}
	}
}

func detectImageDimensions(contentType string, data []byte) (int, int) {
	if !strings.HasPrefix(contentType, "image/") || contentType == "image/svg+xml" {
		return 0, 0
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func randomToken32() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	// 24 bytes base64 RawURLEncoding = exactly 32 URL-safe chars [A-Za-z0-9_-].
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func registerMediaAndUploadRoutes(e *core.ServeEvent, projectDir string) {
	// Studio Media Library drag-and-drop upload (owner authenticated).
	e.Router.POST("/api/sites/media", func(re *core.RequestEvent) error {
		re.Response.Header().Set("Cache-Control", "no-store")
		re.Request.Body = http.MaxBytesReader(re.Response, re.Request.Body, MaxMediaUploadBytes+1<<20)
		if err := re.Request.ParseMultipartForm(16 << 20); err != nil {
			return re.BadRequestError("Expected multipart form upload.", err)
		}
		file, header, err := re.Request.FormFile("file")
		if err != nil {
			return re.BadRequestError("Missing file field.", err)
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, MaxMediaUploadBytes+1))
		if err != nil {
			return re.BadRequestError("Could not read uploaded file.", err)
		}
		if len(data) == 0 || int64(len(data)) > MaxMediaUploadBytes {
			return re.BadRequestError(fmt.Sprintf("File must be between 1 byte and %d MiB.", MaxMediaUploadBytes>>20), nil)
		}
		filename := sanitizeFilename(header.Filename)
		ct := DetectContentType(filename, data)
		suggested := strings.TrimSpace(re.Request.FormValue("suggested_path"))
		if suggested == "" {
			if strings.HasSuffix(strings.ToLower(filename), ".pdf") {
				suggested = "/" + filename
			} else {
				suggested = "/assets/" + filename
			}
		}
		suggested, err = NormalizeSitePath(suggested)
		if err != nil {
			return writeAPIError(re, err)
		}
		altText := strings.TrimSpace(re.Request.FormValue("alt_text"))
		if len(altText) > 500 {
			altText = altText[:500]
		}
		shaHex, err := storeBlob(re.Request.Context(), re.App, projectDir, ct, data)
		if err != nil {
			return re.InternalServerError("Could not store uploaded media.", err)
		}
		w, h := detectImageDimensions(ct, data)
		col, err := re.App.FindCachedCollectionByNameOrId("site_media")
		if err != nil {
			return re.InternalServerError("Media collection missing.", err)
		}
		rec := core.NewRecord(col)
		rec.Set("filename", filename)
		rec.Set("suggested_path", suggested)
		rec.Set("sha256", shaHex)
		rec.Set("content_type", ct)
		rec.Set("size_bytes", len(data))
		rec.Set("width", w)
		rec.Set("height", h)
		rec.Set("alt_text", altText)
		rec.Set("archived_at", "")
		if err := re.App.Save(rec); err != nil {
			return re.InternalServerError("Could not save media metadata.", err)
		}
		recordAuditEvent(re.App, "media.upload", "owner", "", "", map[string]any{
			"media_id": rec.Id, "filename": filename, "suggested_path": suggested, "size_bytes": len(data),
		})
		return re.JSON(http.StatusOK, recordToSiteMedia(rec))
	}).Bind(apis.RequireAuth("users"))

	// Owner-authenticated Media preview/download in Studio UI.
	e.Router.GET("/api/sites/media/{id}", func(re *core.RequestEvent) error {
		id := strings.TrimSpace(re.Request.PathValue("id"))
		rec, err := re.App.FindRecordById("site_media", id)
		if err != nil {
			return re.NotFoundError("Media not found.", nil)
		}
		data, err := loadBlob(re.Request.Context(), re.App, projectDir, rec.GetString("sha256"))
		if err != nil {
			return re.NotFoundError("Media file unavailable.", nil)
		}
		ct := rec.GetString("content_type")
		if ct == "" {
			ct = "application/octet-stream"
		}
		re.Response.Header().Set("Cache-Control", "private, max-age=300")
		re.Response.Header().Set("X-Content-Type-Options", "nosniff")
		// Never execute uploaded HTML/SVG inline on the private Studio origin.
		if isHTMLContentType(ct) || ct == "image/svg+xml" {
			re.Response.Header().Set("Content-Security-Policy", "sandbox")
		}
		re.Response.Header().Set("Content-Type", ct)
		re.Response.WriteHeader(http.StatusOK)
		_, err = re.Response.Write(data)
		return err
	}).Bind(apis.RequireAuth("users"))

	// Owner-authenticated blob viewer (for inspecting files inside Studio UI).
	e.Router.GET("/api/sites/blob/{sha256}", func(re *core.RequestEvent) error {
		shaHex := strings.TrimSpace(re.Request.PathValue("sha256"))
		data, err := loadBlob(re.Request.Context(), re.App, projectDir, shaHex)
		if err != nil {
			return re.NotFoundError("Blob not found.", nil)
		}
		re.Response.Header().Set("Cache-Control", "private, max-age=300")
		re.Response.Header().Set("X-Content-Type-Options", "nosniff")
		re.Response.Header().Set("Content-Security-Policy", "sandbox")
		re.Response.Header().Set("Content-Type", "application/octet-stream")
		re.Response.WriteHeader(http.StatusOK)
		_, err = re.Response.Write(data)
		return err
	}).Bind(apis.RequireAuth("users"))

	// One-time app-signed upload endpoint (token is 32 URL-safe chars, single-use, never logged).
	e.Router.PUT("/api/sites/upload/{token}", func(re *core.RequestEvent) error {
		re.Response.Header().Set("Cache-Control", "no-store")
		token := strings.TrimSpace(re.Request.PathValue("token"))
		if len(token) != 32 {
			return re.NotFoundError("Upload link not found or expired.", nil)
		}
		linkRec, err := re.App.FindFirstRecordByData("site_upload_links", "token_hash", hashToken(token))
		if err != nil || linkRec.GetString("used_at") != "" {
			return re.NotFoundError("Upload link not found or already used.", nil)
		}
		exp, err := time.Parse(time.RFC3339, linkRec.GetString("expires_at"))
		if err != nil || time.Now().UTC().After(exp) {
			return re.NotFoundError("Upload link expired.", nil)
		}
		maxBytes := int64(linkRec.GetInt("max_bytes"))
		if maxBytes <= 0 || maxBytes > MaxUploadLinkBytes {
			maxBytes = MaxUploadLinkBytes
		}
		re.Request.Body = http.MaxBytesReader(re.Response, re.Request.Body, maxBytes)
		body, err := io.ReadAll(io.LimitReader(re.Request.Body, maxBytes+1))
		if err != nil {
			return re.BadRequestError("Failed reading upload body.", err)
		}
		if len(body) == 0 || int64(len(body)) > maxBytes {
			return re.BadRequestError(fmt.Sprintf("Upload size must be between 1 byte and %d bytes.", maxBytes), nil)
		}

		kind := linkRec.GetString("kind")
		switch kind {
		case "blob":
			sum := sha256.Sum256(body)
			gotSHA := hex.EncodeToString(sum[:])
			if want := linkRec.GetString("expected_sha256"); want != "" && want != gotSHA {
				return re.BadRequestError("Uploaded blob SHA-256 does not match expected_sha256.", nil)
			}
			ct := strings.TrimSpace(re.Request.Header.Get("Content-Type"))
			if ct == "" || ct == "application/octet-stream" {
				ct = http.DetectContentType(body)
			}
			if _, err := storeBlob(re.Request.Context(), re.App, projectDir, ct, body); err != nil {
				return re.InternalServerError("Could not store uploaded blob.", err)
			}
			linkRec.Set("used_at", utcNowRFC3339())
			_ = re.App.Save(linkRec)
			return re.JSON(http.StatusOK, map[string]any{
				"ok":         true,
				"kind":       "blob",
				"sha256":     gotSHA,
				"size_bytes": len(body),
			})

		case "zip":
			releaseID := linkRec.GetString("release_id")
			if releaseID == "" {
				return re.BadRequestError("ZIP upload link has no target draft release.", nil)
			}
			relRec, err := re.App.FindRecordById("site_releases", releaseID)
			if err != nil || relRec.GetString("status") != "draft" {
				return re.BadRequestError("Target draft release not found.", nil)
			}
			imported, totalBytes, err := importZipIntoDraft(re.Request.Context(), re.App, projectDir, relRec, body)
			if err != nil {
				return writeAPIError(re, err)
			}
			linkRec.Set("used_at", utcNowRFC3339())
			_ = re.App.Save(linkRec)
			return re.JSON(http.StatusOK, map[string]any{
				"ok":          true,
				"kind":        "zip",
				"release_id":  relRec.Id,
				"version":     relRec.GetInt("version"),
				"file_count":  imported,
				"total_bytes": totalBytes,
			})

		default:
			return re.BadRequestError("Unsupported upload link kind.", nil)
		}
	})
}

func importZipIntoDraft(ctx context.Context, app core.App, projectDir string, relRec *core.Record, zipBytes []byte) (int, int64, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return 0, 0, badRequest("Invalid ZIP archive.")
	}
	if len(zr.File) == 0 {
		return 0, 0, badRequest("ZIP archive is empty.")
	}
	if len(zr.File) > MaxReleaseFiles {
		return 0, 0, badRequest(fmt.Sprintf("ZIP contains more than %d files.", MaxReleaseFiles))
	}

	// Detect optional single top-level wrapper folder (e.g., dist/index.html -> /index.html).
	stripPrefix := detectSingleRootDir(zr.File)

	type stagedFile struct {
		path        string
		sha256      string
		contentType string
		sizeBytes   int64
		isHTML      bool
		excerpt     string
	}
	staged := make([]stagedFile, 0, len(zr.File))
	seen := map[string]bool{}
	var totalBytes int64

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return 0, 0, badRequest("Symlinks are not allowed inside ZIP uploads.")
		}
		name := strings.ReplaceAll(f.Name, "\\", "/")
		name = strings.TrimPrefix(name, "./")
		if strings.HasPrefix(name, "__MACOSX/") || filepath.Base(name) == ".DS_Store" {
			continue
		}
		if stripPrefix != "" && strings.HasPrefix(name, stripPrefix) {
			name = strings.TrimPrefix(name, stripPrefix)
		}
		normPath, err := NormalizeSitePath(name)
		if err != nil {
			return 0, 0, err
		}
		if seen[normPath] {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return 0, 0, badRequest("Could not read ZIP entry.")
		}
		data, err := io.ReadAll(io.LimitReader(rc, MaxSingleFileBytes+1))
		_ = rc.Close()
		if err != nil {
			return 0, 0, badRequest("Could not extract ZIP entry.")
		}
		if int64(len(data)) > MaxSingleFileBytes {
			return 0, 0, badRequest(fmt.Sprintf("File %s exceeds %d MiB limit.", normPath, MaxSingleFileBytes>>20))
		}
		totalBytes += int64(len(data))
		if totalBytes > MaxReleaseBytes {
			return 0, 0, badRequest(fmt.Sprintf("Total uncompressed release exceeds %d MiB limit.", MaxReleaseBytes>>20))
		}
		ct := DetectContentType(normPath, data)
		shaHex, err := storeBlob(ctx, app, projectDir, ct, data)
		if err != nil {
			return 0, 0, err
		}
		seen[normPath] = true
		staged = append(staged, stagedFile{
			path:        normPath,
			sha256:      shaHex,
			contentType: ct,
			sizeBytes:   int64(len(data)),
			isHTML:      isHTMLContentType(ct),
			excerpt:     extractTextExcerpt(normPath, ct, data),
		})
	}
	if len(staged) == 0 {
		return 0, 0, badRequest("ZIP archive contained no publishable files.")
	}

	sort.Slice(staged, func(i, j int) bool { return staged[i].path < staged[j].path })
	h := sha256.New()
	for _, sf := range staged {
		fmt.Fprintf(h, "%s:%s\n", sf.path, sf.sha256)
	}
	manifestSHA := hex.EncodeToString(h.Sum(nil))

	if err := app.RunInTransaction(func(tx core.App) error {
		existing, _ := tx.FindRecordsByFilter("site_files", "release_id = {:r}", "", MaxReleaseFiles+1, 0, dbx.Params{"r": relRec.Id})
		for _, old := range existing {
			if err := tx.Delete(old); err != nil {
				return err
			}
		}
		col, err := tx.FindCachedCollectionByNameOrId("site_files")
		if err != nil {
			return err
		}
		for _, sf := range staged {
			rec := core.NewRecord(col)
			rec.Set("release_id", relRec.Id)
			rec.Set("path", sf.path)
			rec.Set("sha256", sf.sha256)
			rec.Set("content_type", sf.contentType)
			rec.Set("size_bytes", sf.sizeBytes)
			rec.Set("is_html", sf.isHTML)
			rec.Set("text_excerpt", sf.excerpt)
			if err := tx.Save(rec); err != nil {
				return err
			}
		}
		relRec.Set("file_count", len(staged))
		relRec.Set("total_bytes", totalBytes)
		relRec.Set("manifest_sha256", manifestSHA)
		return tx.Save(relRec)
	}); err != nil {
		return 0, 0, err
	}
	return len(staged), totalBytes, nil
}

func detectSingleRootDir(files []*zip.File) string {
	var top string
	for _, f := range files {
		if f.FileInfo().IsDir() {
			continue
		}
		name := strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "./")
		if strings.HasPrefix(name, "__MACOSX/") || filepath.Base(name) == ".DS_Store" {
			continue
		}
		idx := strings.IndexByte(name, '/')
		if idx <= 0 {
			return ""
		}
		dir := name[:idx+1]
		if top == "" {
			top = dir
		} else if top != dir {
			return ""
		}
	}
	// Only strip if the common prefix looks like a build folder (dist/, build/, out/, public/, site/)
	// OR if there's an index.html directly inside it.
	for _, f := range files {
		name := strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "./")
		if name == top+"index.html" {
			return top
		}
	}
	return ""
}
