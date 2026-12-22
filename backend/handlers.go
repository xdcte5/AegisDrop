package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const (
	maxFileBytes    = 500 << 20
	maxDownloads    = 10
	maxPassphrase   = 72 // bcrypt ignores anything longer
	pendingLifetime = 15 * time.Minute
	minTTLSeconds   = 60
	// The S3 lifecycle rule deletes objects after 7 days, counted from upload.
	// Staying a day below it means a live vault never loses its file.
	maxTTLSeconds = 6 * 24 * 60 * 60
)

type server struct {
	apiKey    string
	publicURL string
	vaults    *vaultStore
	files     *fileStore
	attempts  *limiter
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.Handle("POST /api/v1/vaults", s.uploaderOnly(s.createVault))
	mux.Handle("POST /api/v1/vaults/{id}/commit", s.uploaderOnly(s.commitVault))
	mux.Handle("DELETE /api/v1/vaults/{id}", s.uploaderOnly(s.revokeVault))
	mux.Handle("GET /api/v1/vaults/{id}", handler(s.showVault))
	mux.Handle("POST /api/v1/vaults/{id}/download", handler(s.downloadVault))

	mux.HandleFunc("GET /d/{id}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "static/index.html")
	})
	mux.Handle("GET /", http.FileServer(http.Dir("static")))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// The page address is the share link; do not send it to S3.
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}

// apiError is an error whose text is safe to show to the client.
type apiError struct {
	status  int
	message string
}

func (e apiError) Error() string { return e.message }

func badRequest(message string) error { return apiError{http.StatusBadRequest, message} }

// handler is an endpoint that returns its error, so that errors are logged and
// turned into responses in one place.
type handler func(w http.ResponseWriter, r *http.Request) error

func (h handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	err := h(w, r)
	if err == nil {
		return
	}
	var api apiError
	switch {
	case errors.As(err, &api):
	case errors.Is(err, errNotFound):
		api = apiError{http.StatusNotFound, err.Error()}
	case errors.Is(err, errGone):
		api = apiError{http.StatusGone, err.Error()}
	default:
		slog.Error("request failed", "route", r.Pattern, "err", err)
		api = apiError{http.StatusInternalServerError, "internal error"}
	}
	writeJSON(w, api.status, map[string]string{"error": api.message})
}

func (s *server) uploaderOnly(next handler) http.Handler {
	want := sha256.Sum256([]byte(s.apiKey))
	return handler(func(w http.ResponseWriter, r *http.Request) error {
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		// Comparing hashes keeps the comparison constant-time for any length.
		got := sha256.Sum256([]byte(key))
		if !ok || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			return apiError{http.StatusUnauthorized, "invalid API key"}
		}
		return next(w, r)
	})
}

type createRequest struct {
	Filename     string `json:"filename"`
	SizeBytes    int64  `json:"size_bytes"`
	TTLSeconds   int64  `json:"ttl_seconds"`
	MaxDownloads int    `json:"max_downloads"`
	Passphrase   string `json:"passphrase"`
}

func (c createRequest) validate() error {
	switch {
	case c.Filename == "" || len(c.Filename) > 255 || !utf8.ValidString(c.Filename) || strings.ContainsFunc(c.Filename, unicode.IsControl):
		return badRequest("filename must be 1 to 255 bytes with no control characters")
	case c.SizeBytes < 1 || c.SizeBytes > maxFileBytes:
		return badRequest(fmt.Sprintf("file size must be between 1 byte and %d MiB", maxFileBytes>>20))
	case c.TTLSeconds < minTTLSeconds || c.TTLSeconds > maxTTLSeconds:
		return badRequest("ttl_seconds must be between 1 minute and 6 days")
	case c.MaxDownloads < 1 || c.MaxDownloads > maxDownloads:
		return badRequest(fmt.Sprintf("max_downloads must be between 1 and %d", maxDownloads))
	case len(c.Passphrase) > maxPassphrase:
		return badRequest(fmt.Sprintf("passphrase must be at most %d bytes", maxPassphrase))
	}
	return nil
}

func (s *server) createVault(w http.ResponseWriter, r *http.Request) error {
	var req createRequest
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	if err := req.validate(); err != nil {
		return err
	}
	now := time.Now()
	v := vault{
		ID:           newVaultID(),
		Filename:     req.Filename,
		SizeBytes:    req.SizeBytes,
		Status:       statusPending,
		MaxDownloads: req.MaxDownloads,
		TTLSeconds:   req.TTLSeconds,
		ExpiresAt:    now.Add(pendingLifetime).Unix(),
		CreatedAt:    now.Unix(),
	}
	if req.Passphrase != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(req.Passphrase), bcrypt.DefaultCost)
		if err != nil {
			return fmt.Errorf("hash passphrase: %w", err)
		}
		v.PassphraseHash = hash
	}
	uploadURL, err := s.files.uploadURL(r.Context(), v.ID, v.SizeBytes)
	if err != nil {
		return err
	}
	if err := s.vaults.create(r.Context(), v); err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"vault_id":   v.ID,
		"upload_url": uploadURL,
		"expires_at": v.ExpiresAt,
	})
	return nil
}

func (s *server) commitVault(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	v, err := s.vaults.get(r.Context(), id)
	if err != nil {
		return err
	}
	if v.Status == statusRevoked || v.ExpiresAt <= time.Now().Unix() {
		return errGone
	}
	// The uploader may be repeating a commit whose response was lost.
	if v.Status == statusActive {
		s.writeShareLink(w, v.ID, v.ExpiresAt)
		return nil
	}
	size, err := s.files.size(r.Context(), id)
	if errors.Is(err, errNotUploaded) {
		return apiError{http.StatusConflict, err.Error()}
	}
	if err != nil {
		return err
	}
	if size != v.SizeBytes {
		return apiError{http.StatusConflict, "uploaded size does not match the declared size"}
	}
	now := time.Now()
	expiresAt := now.Unix() + v.TTLSeconds
	if err := s.vaults.activate(r.Context(), id, now, expiresAt); err != nil {
		return err
	}
	s.writeShareLink(w, id, expiresAt)
	return nil
}

func (s *server) writeShareLink(w http.ResponseWriter, id string, expiresAt int64) {
	writeJSON(w, http.StatusOK, map[string]any{
		"share_url":  s.publicURL + "/d/" + id,
		"expires_at": expiresAt,
	})
}

func (s *server) showVault(w http.ResponseWriter, r *http.Request) error {
	v, err := s.vaults.get(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if !v.downloadable(time.Now()) {
		return errGone
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"filename":            v.Filename,
		"size_bytes":          v.SizeBytes,
		"requires_passphrase": v.PassphraseHash != nil,
		"remaining_downloads": v.MaxDownloads - v.DownloadCount,
		"expires_at":          v.ExpiresAt,
	})
	return nil
}

func (s *server) downloadVault(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	if err := readJSON(w, r, &req); err != nil {
		return err
	}
	id := r.PathValue("id")
	v, err := s.vaults.get(r.Context(), id)
	if err != nil {
		return err
	}
	// This early check only avoids needless bcrypt work. claimDownload decides.
	if !v.downloadable(time.Now()) {
		return errGone
	}
	if v.PassphraseHash != nil {
		if err := s.checkPassphrase(v, req.Passphrase); err != nil {
			return err
		}
	}
	// Presign before claiming, so a signing failure does not cost a use.
	url, err := s.files.downloadURL(r.Context(), id, v.Filename)
	if err != nil {
		return err
	}
	if err := s.vaults.claimDownload(r.Context(), id, time.Now()); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"download_url": url})
	return nil
}

func (s *server) checkPassphrase(v vault, passphrase string) error {
	if !s.attempts.allow(v.ID, time.Now()) {
		return apiError{http.StatusTooManyRequests, "too many attempts, try again in a minute"}
	}
	err := bcrypt.CompareHashAndPassword(v.PassphraseHash, []byte(passphrase))
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return apiError{http.StatusForbidden, "wrong passphrase"}
	}
	if err != nil {
		return fmt.Errorf("compare passphrase: %w", err)
	}
	s.attempts.reset(v.ID)
	return nil
}

func (s *server) revokeVault(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	// Revoke first: if the delete fails the vault is already closed, and the
	// request can be repeated.
	if err := s.vaults.revoke(r.Context(), id); err != nil {
		return err
	}
	if err := s.files.delete(r.Context(), id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func newVaultID() string {
	b := make([]byte, 16)
	rand.Read(b) // documented never to fail since Go 1.24
	return base64.RawURLEncoding.EncodeToString(b)
}

func readJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(dst); err != nil {
		return badRequest("request body is not valid JSON")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Warn("write response", "err", err)
	}
}
