package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/benngarcia/citop/internal/model"
)

type etagEntry struct {
	etag string
	body []byte
}

// ETagClient wraps an http.Client with in-memory ETag / If-None-Match caching
// and safe completed-run hydration persistence.
type ETagClient struct {
	Client *http.Client

	mu        sync.RWMutex
	etags     map[string]etagEntry
	hydrated  map[string][]model.Job // key: provider:repo:runID
	cachePath string
}

// NewETagClient returns a new HTTP client with ETag and hydration caching.
func NewETagClient(timeout time.Duration, enableDiskCache bool) *ETagClient {
	if timeout <= 0 {
		timeout = 12 * time.Second
	}
	c := &ETagClient{
		Client:   &http.Client{Timeout: timeout},
		etags:    make(map[string]etagEntry),
		hydrated: make(map[string][]model.Job),
	}
	if enableDiskCache {
		if dir, err := os.UserCacheDir(); err == nil && dir != "" {
			c.cachePath = filepath.Join(dir, "citop", "hydration-v1.json")
			c.loadHydrationDiskCache()
		}
	}
	return c
}

// GetJSON performs a GET with If-None-Match ETag revalidation and returns raw bytes.
func (c *ETagClient) GetJSON(ctx context.Context, req *http.Request) ([]byte, RateInfo, int, error) {
	key := req.URL.String()

	c.mu.RLock()
	cached, hasCached := c.etags[key]
	c.mu.RUnlock()

	if hasCached && cached.etag != "" {
		req.Header.Set("If-None-Match", cached.etag)
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "citop/0.1")
	}

	resp, err := c.Client.Do(req.WithContext(ctx))
	if err != nil {
		return nil, RateInfo{Remaining: -1}, 0, redactError(err)
	}
	defer resp.Body.Close()

	rate := parseRateHeaders(resp.Header)

	if resp.StatusCode == http.StatusNotModified && hasCached {
		rate.CacheHit = true
		return cached.body, rate, http.StatusOK, nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, rate, resp.StatusCode, redactError(err)
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if etag := resp.Header.Get("ETag"); etag != "" {
			c.mu.Lock()
			if len(c.etags) > 256 {
				c.etags = make(map[string]etagEntry)
			}
			c.etags[key] = etagEntry{etag: etag, body: body}
			c.mu.Unlock()
		}
	}
	return body, rate, resp.StatusCode, nil
}

// GetHydratedJobs retrieves cached immutable jobs for a completed run.
func (c *ETagClient) GetHydratedJobs(key string) ([]model.Job, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	jobs, ok := c.hydrated[key]
	if !ok {
		return nil, false
	}
	cp := make([]model.Job, len(jobs))
	copy(cp, jobs)
	return cp, true
}

// PutHydratedJobs stores immutable jobs for a completed run.
func (c *ETagClient) PutHydratedJobs(key string, jobs []model.Job) {
	c.mu.Lock()
	if len(c.hydrated) > 400 {
		// Evict roughly half to stay bounded without external deps.
		n := 0
		for k := range c.hydrated {
			delete(c.hydrated, k)
			n++
			if n >= 200 {
				break
			}
		}
	}
	cp := make([]model.Job, len(jobs))
	copy(cp, jobs)
	c.hydrated[key] = cp
	c.mu.Unlock()
	c.saveHydrationDiskCache()
}

func (c *ETagClient) loadHydrationDiskCache() {
	if c.cachePath == "" {
		return
	}
	b, err := os.ReadFile(c.cachePath)
	if err != nil || len(b) == 0 {
		return
	}
	var loaded map[string][]model.Job
	if err := json.Unmarshal(b, &loaded); err != nil {
		return
	}
	c.mu.Lock()
	c.hydrated = loaded
	c.mu.Unlock()
}

func (c *ETagClient) saveHydrationDiskCache() {
	if c.cachePath == "" {
		return
	}
	c.mu.RLock()
	snap := make(map[string][]model.Job, len(c.hydrated))
	for k, v := range c.hydrated {
		// Strip failure log snippets before writing metadata cache.
		cleaned := make([]model.Job, len(v))
		for i, j := range v {
			j.FailureSnippet = ""
			cleaned[i] = j
		}
		snap[k] = cleaned
	}
	c.mu.RUnlock()

	data, err := json.Marshal(snap)
	if err != nil {
		return
	}
	dir := filepath.Dir(c.cachePath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	tmp := c.cachePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, c.cachePath)
}

func parseRateHeaders(h http.Header) RateInfo {
	r := RateInfo{Remaining: -1}
	if v := h.Get("X-RateLimit-Remaining"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			r.Remaining = n
		}
	} else if v := h.Get("RateLimit-Remaining"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			r.Remaining = n
		}
	}
	if v := h.Get("X-RateLimit-Limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			r.Limit = n
		}
	} else if v := h.Get("RateLimit-Limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			r.Limit = n
		}
	}
	if v := h.Get("X-RateLimit-Reset"); v != "" {
		if ts, err := strconv.ParseInt(v, 10, 64); err == nil {
			r.ResetAt = time.Unix(ts, 0)
		}
	}
	return r
}

// redactError ensures credentials or bearer tokens never leak into error banners.
func redactError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	for _, prefix := range []string{"ghp_", "gho_", "ghu_", "ghs_", "github_pat_", "glpat-", "bkua_", "CCIPAT_"} {
		for {
			idx := strings.Index(msg, prefix)
			if idx < 0 {
				break
			}
			end := idx + len(prefix)
			for end < len(msg) && msg[end] != ' ' && msg[end] != '"' && msg[end] != '\'' && msg[end] != '&' {
				end++
			}
			msg = msg[:idx] + "[REDACTED]" + msg[end:]
		}
	}
	return fmt.Errorf("%s", msg)
}
