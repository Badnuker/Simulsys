package dataplane

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode"

	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/httpapi"
)

func (h *Handler) handleAttachmentArchive(w http.ResponseWriter, r *http.Request) {
	principal, ok := h.authMW.AuthenticateHuman(w, r)
	if !ok {
		return
	}
	if h.submissionAuthz == nil {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "attachment download not authorized", nil)
		return
	}
	files, err := h.submissionAuthz.DownloadableAttachments(r.Context(), principal, r.PathValue("submission_id"), r.URL.Query().Get("member_id"), r.URL.Query()["ref"])
	if err != nil {
		httpapi.WriteError(w, r, http.StatusInternalServerError, httpapi.CodeInternalError, "attachment authorization failed", nil)
		return
	}
	if len(files) == 0 {
		httpapi.WriteError(w, r, http.StatusForbidden, httpapi.CodeForbidden, "attachment download not authorized", nil)
		return
	}
	for _, file := range files {
		if !h.allowArtifactContent(w, r, file.SHA256) {
			return
		}
	}
	w.Header().Set("Content-Disposition", `attachment; filename="attachments.zip"`)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	archive := zip.NewWriter(w)
	for i, file := range files {
		// A flat, numbered namespace prevents traversal, device names and duplicate entries.
		name := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
				return '_'
			}
			return r
		}, file.Name)
		reader, obj, _, err := h.blobSvc.OpenBlob(r.Context(), file.SHA256)
		if err != nil {
			if i == 0 {
				w.Header().Del("Content-Disposition")
				h.writeBlobError(w, r, err)
				return
			}
			panic(http.ErrAbortHandler) // never finalize a partial archive
		}
		entry, err := archive.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%02d-%s", i+1, name), Method: zip.Store})
		if err == nil {
			err = copyVerifiedBlob(entry, reader, obj.SizeBytes, file.SHA256)
		}
		reader.Close()
		if err != nil {
			panic(http.ErrAbortHandler)
		}
	}
	if err := archive.Close(); err != nil {
		panic(http.ErrAbortHandler)
	}
}

// Verify the full object before allowing the caller to finish the HTTP response.
// Read at most one extra byte so appended data also fails the size check.
func copyVerifiedBlob(dst io.Writer, src io.Reader, size int64, digest string) error {
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(src, size+1))
	if err != nil {
		return err
	}
	if n != size {
		return blobstore.ErrSizeMismatch
	}
	if hex.EncodeToString(hash.Sum(nil)) != digest {
		return blobstore.ErrDigestMismatch
	}
	return nil
}
