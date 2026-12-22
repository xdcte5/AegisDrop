package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
)

const testKey = "test-api-key-0123456789"

// The tests need the emulator: docker compose up -d --wait aws
func TestMain(m *testing.M) {
	// Fixed fake credentials, so a test run can never touch a real account.
	os.Setenv("AWS_ACCESS_KEY_ID", "test")
	os.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	os.Setenv("AWS_REGION", "ap-northeast-1")
	os.Setenv("AWS_ENDPOINT_URL", "http://localhost:4566")
	os.Exit(m.Run())
}

func newTestServer(t *testing.T, opts ...func(*config.LoadOptions) error) (*server, *httptest.Server) {
	t.Helper()
	cfg, err := config.LoadDefaultConfig(t.Context(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{
		apiKey:    testKey,
		publicURL: "http://vault.test",
		vaults:    newVaultStore(cfg, "aegisdrop_vaults"),
		files:     newFileStore(cfg, "aegisdrop"),
		attempts:  newLimiter(5, time.Minute),
	}
	ts := httptest.NewServer(s.routes())
	t.Cleanup(ts.Close)
	return s, ts
}

type reply struct {
	status      int
	Error       string `json:"error"`
	VaultID     string `json:"vault_id"`
	UploadURL   string `json:"upload_url"`
	ShareURL    string `json:"share_url"`
	DownloadURL string `json:"download_url"`
	Filename    string `json:"filename"`
	Remaining   int    `json:"remaining_downloads"`
	NeedsPass   bool   `json:"requires_passphrase"`
	ExpiresAt   int64  `json:"expires_at"`
}

// call is safe to use from goroutines: it reports with Errorf, not Fatalf.
func call(t *testing.T, method, url, key string, body any) reply {
	t.Helper()
	var r reply
	payload, err := json.Marshal(body)
	if err != nil {
		t.Errorf("marshal: %v", err)
		return r
	}
	req, err := http.NewRequest(method, url, bytes.NewReader(payload))
	if err != nil {
		t.Errorf("new request: %v", err)
		return r
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Errorf("%s %s: %v", method, url, err)
		return r
	}
	defer resp.Body.Close()
	r.status = resp.StatusCode
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil && !errors.Is(err, io.EOF) {
		t.Errorf("decode reply: %v", err)
	}
	return r
}

func put(t *testing.T, url, body string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("If-None-Match", "*")
	req.Header.Set("Content-Type", "text/html")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func wantStatus(t *testing.T, what string, got, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: got status %d, want %d", what, got, want)
	}
}

const (
	content = "hello vault"
	// Differs from pendingLifetime, so the two cannot be mixed up unnoticed.
	testTTL = 7200
)

func createVault(t *testing.T, api string, maxDownloads int, passphrase string) reply {
	t.Helper()
	r := call(t, "POST", api, testKey, createRequest{
		Filename: "résumé 1.txt", SizeBytes: int64(len(content)),
		TTLSeconds: testTTL, MaxDownloads: maxDownloads, Passphrase: passphrase,
	})
	wantStatus(t, "create", r.status, 201)
	return r
}

// activeVault uploads and commits a file, and returns the vault's API URL.
func activeVault(t *testing.T, ts *httptest.Server, maxDownloads int, passphrase string) (id, vaultURL string) {
	t.Helper()
	api := ts.URL + "/api/v1/vaults"
	v := createVault(t, api, maxDownloads, passphrase)
	wantStatus(t, "upload", put(t, v.UploadURL, content), 200)
	c := call(t, "POST", api+"/"+v.VaultID+"/commit", testKey, nil)
	wantStatus(t, "commit", c.status, 200)
	if c.ShareURL != "http://vault.test/d/"+v.VaultID {
		t.Fatalf("share_url = %q", c.ShareURL)
	}
	if left := c.ExpiresAt - time.Now().Unix(); left < testTTL-10 || left > testTTL {
		t.Fatalf("vault expires in %ds, want %d", left, testTTL)
	}
	return v.VaultID, api + "/" + v.VaultID
}

func wantURLLifetime(t *testing.T, signedURL, seconds string) {
	t.Helper()
	u, err := url.Parse(signedURL)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Query().Get("X-Amz-Expires"); got != seconds {
		t.Errorf("URL lifetime = %ss, want %ss", got, seconds)
	}
}

func TestDownloadReturnsTheFile(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)
	_, vaultURL := activeVault(t, ts, 2, "")

	d := call(t, "POST", vaultURL+"/download", "", struct{}{})
	wantStatus(t, "download", d.status, 200)
	wantURLLifetime(t, d.DownloadURL, "60")
	resp, err := http.Get(d.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != content {
		t.Errorf("body = %q", body)
	}
	if got := resp.Header.Get("Content-Disposition"); got != "attachment; filename*=utf-8''r%C3%A9sum%C3%A9%201.txt" {
		t.Errorf("Content-Disposition = %q", got)
	}
	// Uploaded as text/html, which a browser would otherwise render.
	if got := resp.Header.Get("Content-Type"); got != "application/octet-stream" {
		t.Errorf("Content-Type = %q", got)
	}
	if r := call(t, "GET", vaultURL, "", nil); r.Remaining != 1 || r.NeedsPass {
		t.Errorf("got remaining_downloads %d, requires_passphrase %t, want 1, false", r.Remaining, r.NeedsPass)
	}
}

func TestConcurrentDownloads(t *testing.T) {
	t.Parallel()
	for _, limit := range []int{1, 10} {
		s, ts := newTestServer(t)

		_, vaultURL := activeVault(t, ts, limit, "")
		statuses := race(50, func() int {
			return call(t, "POST", vaultURL+"/download", "", struct{}{}).status
		})
		if statuses[200] != limit || statuses[410] != 50-limit {
			t.Errorf("limit %d over HTTP: got %v", limit, statuses)
		}

		// The handler's early check can turn callers away before they race, so
		// also hit the conditional update on its own.
		id, _ := activeVault(t, ts, limit, "")
		errs := race(50, func() error { return s.vaults.claimDownload(context.Background(), id, time.Now()) })
		if errs[nil] != limit || errs[errGone] != 50-limit {
			t.Errorf("limit %d at the store: got %v", limit, errs)
		}
	}
}

// race runs f in n goroutines released together and counts the results.
func race[T comparable](n int, f func() T) map[T]int {
	start := make(chan struct{})
	results := make([]T, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			results[i] = f()
		})
	}
	close(start)
	wg.Wait()
	counts := map[T]int{}
	for _, r := range results {
		counts[r]++
	}
	return counts
}

// dropUpdate lets every UpdateItem reach DynamoDB but loses the first response,
// as a network fault would.
type dropUpdate struct{ dropped atomic.Bool }

func (d *dropUpdate) Do(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultClient.Do(r)
	if err == nil && strings.HasSuffix(r.Header.Get("X-Amz-Target"), ".UpdateItem") && d.dropped.CompareAndSwap(false, true) {
		resp.Body.Close()
		return nil, io.ErrUnexpectedEOF
	}
	return resp, err
}

func TestLostDatabaseResponse(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)

	t.Run("download costs one use", func(t *testing.T) {
		id, vaultURL := activeVault(t, ts, 10, "")
		_, faulty := newTestServer(t, config.WithHTTPClient(&dropUpdate{}))
		wantStatus(t, "download", call(t, "POST", faulty.URL+"/api/v1/vaults/"+id+"/download", "", struct{}{}).status, 500)
		if r := call(t, "GET", vaultURL, "", nil); r.Remaining != 9 {
			t.Errorf("remaining_downloads = %d, want 9", r.Remaining)
		}
	})

	t.Run("commit can be repeated", func(t *testing.T) {
		v := createVault(t, ts.URL+"/api/v1/vaults", 1, "")
		wantStatus(t, "upload", put(t, v.UploadURL, content), 200)
		_, faulty := newTestServer(t, config.WithHTTPClient(&dropUpdate{}))
		commit := faulty.URL + "/api/v1/vaults/" + v.VaultID + "/commit"
		wantStatus(t, "commit", call(t, "POST", commit, testKey, nil).status, 500)
		wantStatus(t, "repeated commit", call(t, "POST", commit, testKey, nil).status, 200)
	})
}

func TestRepeatedCommitKeepsExpiry(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t)
	commit := func(expiresAt int64) (string, reply) {
		v := vault{ID: newVaultID(), Status: statusActive, MaxDownloads: 1, TTLSeconds: 3600, ExpiresAt: expiresAt}
		if err := s.vaults.create(t.Context(), v); err != nil {
			t.Fatal(err)
		}
		return v.ID, call(t, "POST", ts.URL+"/api/v1/vaults/"+v.ID+"/commit", testKey, nil)
	}
	now := time.Now().Unix()
	id, r := commit(now + 100)
	wantStatus(t, "commit of an active vault", r.status, 200)
	if r.ExpiresAt != now+100 || r.ShareURL != "http://vault.test/d/"+id {
		t.Errorf("got expires_at %d and share_url %q, want the original expiry %d and link", r.ExpiresAt, r.ShareURL, now+100)
	}
	_, r = commit(now - 1)
	wantStatus(t, "commit of an expired vault", r.status, 410)
}

func TestExpiredVaultIsGone(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t)
	v := vault{ID: newVaultID(), Status: statusActive, MaxDownloads: 5, ExpiresAt: time.Now().Unix() - 1}
	if err := s.vaults.create(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	vaultURL := ts.URL + "/api/v1/vaults/" + v.ID
	wantStatus(t, "show", call(t, "GET", vaultURL, "", nil).status, 410)
	wantStatus(t, "download", call(t, "POST", vaultURL+"/download", "", struct{}{}).status, 410)
	if err := s.vaults.claimDownload(t.Context(), v.ID, time.Now()); !errors.Is(err, errGone) {
		t.Errorf("claim: got %v, want errGone", err)
	}

	v.ID, v.Status = newVaultID(), statusPending
	if err := s.vaults.create(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, "commit", call(t, "POST", ts.URL+"/api/v1/vaults/"+v.ID+"/commit", testKey, nil).status, 410)
	if err := s.vaults.activate(t.Context(), v.ID, time.Now(), time.Now().Unix()+60); !errors.Is(err, errGone) {
		t.Errorf("activate: got %v, want errGone", err)
	}
}

func TestRevoke(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t)
	id, vaultURL := activeVault(t, ts, 5, "")
	wantStatus(t, "revoke", call(t, "DELETE", vaultURL, testKey, nil).status, 204)
	wantStatus(t, "repeat revoke", call(t, "DELETE", vaultURL, testKey, nil).status, 204)
	wantStatus(t, "download", call(t, "POST", vaultURL+"/download", "", struct{}{}).status, 410)
	wantStatus(t, "commit", call(t, "POST", vaultURL+"/commit", testKey, nil).status, 410)
	if _, err := s.files.size(t.Context(), id); !errors.Is(err, errNotUploaded) {
		t.Errorf("object after revoke: got %v, want errNotUploaded", err)
	}
	// A revoke that lands between commit's read and its write.
	if err := s.vaults.activate(t.Context(), id, time.Now(), time.Now().Unix()+60); !errors.Is(err, errGone) {
		t.Errorf("activate after revoke: got %v, want errGone", err)
	}
	// The same for a download.
	if err := s.vaults.claimDownload(t.Context(), id, time.Now()); !errors.Is(err, errGone) {
		t.Errorf("claim after revoke: got %v, want errGone", err)
	}
}

func TestPassphrase(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)
	_, vaultURL := activeVault(t, ts, 10, "open sesame")
	try := func(p string) int {
		return call(t, "POST", vaultURL+"/download", "", map[string]string{"passphrase": p}).status
	}
	wantStatus(t, "missing passphrase", try(""), 403)
	wantStatus(t, "wrong passphrase", try("nope"), 403)
	r := call(t, "GET", vaultURL, "", nil)
	if r.Remaining != 10 {
		t.Fatalf("wrong passphrase used up a download: %d left", r.Remaining)
	}
	if !r.NeedsPass {
		t.Error("requires_passphrase = false for a vault with one")
	}
	wantStatus(t, "right passphrase", try("open sesame"), 200)

	// Parallel guesses must not get more than the five allowed.
	got := race(20, func() int { return try("nope") })
	if got[403] != 5 || got[429] != 15 {
		t.Errorf("20 wrong guesses: got %v, want 5x403 and 15x429", got)
	}
	wantStatus(t, "right passphrase while limited", try("open sesame"), 429)
}

func TestLimiterWindow(t *testing.T) {
	t.Parallel()
	l := newLimiter(1, time.Minute)
	now := time.Now()
	if !l.allow("a", now) || l.allow("a", now.Add(59*time.Second)) || !l.allow("a", now.Add(time.Minute)) {
		t.Error("want: allowed, blocked inside the window, allowed after it")
	}
}

func TestUploadIsBoundToSizeAndWrittenOnce(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)
	api := ts.URL + "/api/v1/vaults"
	v := createVault(t, api, 1, "")
	u, err := url.Parse(v.UploadURL)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Query().Get("X-Amz-SignedHeaders"); got != "content-length;host;if-none-match" {
		t.Errorf("signed headers = %q", got)
	}
	wantURLLifetime(t, v.UploadURL, "300")

	commit := api + "/" + v.VaultID + "/commit"
	wantStatus(t, "commit before upload", call(t, "POST", commit, testKey, nil).status, 409)
	wantStatus(t, "oversized upload", put(t, v.UploadURL, content+"!"), 403)
	wantStatus(t, "upload", put(t, v.UploadURL, content), 200)
	wantStatus(t, "second upload", put(t, v.UploadURL, "HELLO VAULT"), 412)
	wantStatus(t, "commit", call(t, "POST", commit, testKey, nil).status, 200)
}

func TestCommitChecksStoredSize(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t)
	v := vault{ID: newVaultID(), Status: statusPending, SizeBytes: 5, ExpiresAt: time.Now().Unix() + 60}
	if err := s.vaults.create(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	u, err := s.files.uploadURL(t.Context(), v.ID, int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, "upload", put(t, u, content), 200)
	wantStatus(t, "commit", call(t, "POST", ts.URL+"/api/v1/vaults/"+v.ID+"/commit", testKey, nil).status, 409)
}

func TestUploaderRoutesNeedTheKey(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)
	_, vaultURL := activeVault(t, ts, 1, "")
	for _, key := range []string{"", "wrong"} {
		wantStatus(t, "create", call(t, "POST", ts.URL+"/api/v1/vaults", key, nil).status, 401)
		wantStatus(t, "commit", call(t, "POST", vaultURL+"/commit", key, nil).status, 401)
		wantStatus(t, "revoke", call(t, "DELETE", vaultURL, key, nil).status, 401)
	}
}

func TestCreateValidation(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)
	for name, change := range map[string]func(*createRequest){
		"empty filename":     func(c *createRequest) { c.Filename = "" },
		"newline filename":   func(c *createRequest) { c.Filename = "a\r\nb" },
		"empty file":         func(c *createRequest) { c.SizeBytes = 0 },
		"file too large":     func(c *createRequest) { c.SizeBytes = maxFileBytes + 1 },
		"outlives lifecycle": func(c *createRequest) { c.TTLSeconds = 7 * 24 * 60 * 60 },
		"no downloads":       func(c *createRequest) { c.MaxDownloads = 0 },
		"too many downloads": func(c *createRequest) { c.MaxDownloads = 11 },
		"long passphrase":    func(c *createRequest) { c.Passphrase = strings.Repeat("x", 73) },
	} {
		req := createRequest{Filename: "a.txt", SizeBytes: 1, TTLSeconds: 60, MaxDownloads: 1}
		change(&req)
		if got := call(t, "POST", ts.URL+"/api/v1/vaults", testKey, req).status; got != 400 {
			t.Errorf("%s: got %d, want 400", name, got)
		}
	}
}

func TestUnknownVaultIsNotFound(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t)
	vaultURL := ts.URL + "/api/v1/vaults/" + newVaultID()
	wantStatus(t, "show", call(t, "GET", vaultURL, "", nil).status, 404)
	wantStatus(t, "revoke", call(t, "DELETE", vaultURL, testKey, nil).status, 404)
	if err := s.vaults.claimDownload(t.Context(), newVaultID(), time.Now()); !errors.Is(err, errNotFound) {
		t.Errorf("claim: got %v, want errNotFound", err)
	}
}

func TestInternalErrorsStayInternal(t *testing.T) {
	t.Parallel()
	s, ts := newTestServer(t)
	s.vaults.table = "no-such-table"
	r := call(t, "GET", ts.URL+"/api/v1/vaults/x", "", nil)
	if r.status != 500 || r.Error != "internal error" {
		t.Errorf("got %d %q, want 500 with no detail", r.status, r.Error)
	}
}
