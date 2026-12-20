package main

import (
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultHydraURL      = "https://hydra.nixos.org"
	hydraThrottledStatus = "Hydra Error (Throttled)"
)

var (
	statusImgRe = regexp.MustCompile(`<img[^>]+class=["']build-status["'][^>]*alt=["']([^"']+)["']|<img[^>]+alt=["']([^"']+)["'][^>]*class=["']build-status["']`)
	timestampRe = regexp.MustCompile(`<time[^>]+data-timestamp=["']([0-9]+)["']`)

	okStatuses = map[string]bool{
		"Succeeded":      true,
		"Cancelled":      true,
		"No data":        true,
		"No recent data": true,
	}
)

// HydraClient queries Hydra politely with a single-flight rate limiter,
// adaptive rate scaling, Retry-After / exponential backoff on transient errors
// (never tripping a permanent global lockout), and strict context cancellation.
type HydraClient struct {
	client       *http.Client
	hydraURL     string
	userAgent    string
	baseInterval time.Duration
	curInterval  time.Duration
	baseBackoff  time.Duration
	maxBackoff   time.Duration
	maxInterval  time.Duration
	jitterMax    time.Duration
	maxAttempts  int
	lastRequest  time.Time
	mu           sync.Mutex
}

func newHydraClient(hydraURL, userAgent string, minInterval time.Duration) *HydraClient {
	transport := &http.Transport{
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 2,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 15 * time.Second,
	}
	return &HydraClient{
		client: &http.Client{
			Transport: transport,
			Timeout:   45 * time.Second,
		},
		hydraURL:     strings.TrimRight(hydraURL, "/"),
		userAgent:    userAgent,
		baseInterval: minInterval,
		curInterval:  minInterval,
		baseBackoff:  5 * time.Second,
		maxBackoff:   90 * time.Second,
		maxInterval:  60 * time.Second,
		jitterMax:    time.Second,
		maxAttempts:  6,
	}
}

func isRetryableHydraStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// QueryBuildStatus fetches the latest build status for a single Hydra job.
// jobPrefix is "" for nixpkgs/* jobsets or "nixpkgs." for nixos/* jobsets.
func (h *HydraClient) QueryBuildStatus(ctx context.Context, project, jobset, jobPrefix, pkgName, platform string) (status, jobURL string) {
	jobName := fmt.Sprintf("%s%s.%s", jobPrefix, pkgName, platform)
	jobURL = fmt.Sprintf("%s/job/%s/%s/%s/all", h.hydraURL, project, jobset, jobName)

	h.mu.Lock()
	defer h.mu.Unlock()

	var statusCode int
	var body []byte
	var lastReason string

	attempts := max(1, h.maxAttempts)
	for attempt := 0; attempt < attempts; attempt++ {
		if ctx.Err() != nil {
			return hydraThrottledStatus, jobURL
		}

		if !h.lastRequest.IsZero() && h.curInterval > 0 {
			wait := h.curInterval - time.Since(h.lastRequest)
			if wait > 0 {
				if h.jitterMax > 0 {
					wait += time.Duration(rand.IntN(int(min(h.jitterMax, 500*time.Millisecond))))
				}
				if !sleepContext(ctx, wait) {
					return hydraThrottledStatus, jobURL
				}
			}
		}
		h.lastRequest = time.Now()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, jobURL, nil)
		if err != nil {
			return "Request error", jobURL
		}
		req.Header.Set("User-Agent", h.userAgent)

		resp, err := h.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return hydraThrottledStatus, jobURL
			}
			lastReason = "Hydra network error"
			h.curInterval = min(max(h.curInterval*2, h.baseBackoff), h.maxInterval)
			if attempt+1 < attempts {
				wait := h.backoffDelay("", attempt)
				fmt.Fprintf(os.Stderr, "[hydra] retrying %s (%v) in %s (attempt %d/%d)\n",
					jobName, err, wait.Round(time.Millisecond), attempt+1, attempts)
				if !sleepContext(ctx, wait) {
					return hydraThrottledStatus, jobURL
				}
			}
			continue
		}

		statusCode = resp.StatusCode
		b, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()

		if isRetryableHydraStatus(statusCode) {
			lastReason = fmt.Sprintf("HTTP %d", statusCode)
			h.curInterval = min(max(h.curInterval*2, h.baseBackoff), h.maxInterval)
			if attempt+1 < attempts {
				wait := h.backoffDelay(resp.Header.Get("Retry-After"), attempt)
				fmt.Fprintf(os.Stderr, "[hydra] retrying %s (%s) in %s (attempt %d/%d)\n",
					jobName, lastReason, wait.Round(time.Millisecond), attempt+1, attempts)
				if !sleepContext(ctx, wait) {
					return hydraThrottledStatus, jobURL
				}
			}
			continue
		}

		if readErr != nil {
			lastReason = "Read error"
			if attempt+1 < attempts {
				wait := h.backoffDelay("", attempt)
				if !sleepContext(ctx, wait) {
					return hydraThrottledStatus, jobURL
				}
			}
			continue
		}

		if h.curInterval > h.baseInterval {
			h.curInterval = max(h.baseInterval, h.curInterval/2)
		}
		body = b
		lastReason = ""
		break
	}

	if lastReason != "" {
		switch lastReason {
		case "Hydra network error", "HTTP 429", "HTTP 503":
			return hydraThrottledStatus, jobURL
		default:
			return lastReason, jobURL
		}
	}

	if statusCode != http.StatusOK {
		// Hydra returns 404 for nonexistent jobs on a branch/platform.
		if statusCode == http.StatusNotFound {
			return "No data", jobURL
		}
		return fmt.Sprintf("HTTP %d", statusCode), jobURL
	}

	return parseHydraBuildHTML(string(body)), jobURL
}

func (h *HydraClient) backoffDelay(retryAfter string, attempt int) time.Duration {
	if s, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && s > 0 && s <= 120 {
		return time.Duration(s) * time.Second
	}
	base := h.baseBackoff * (1 << min(attempt, 6))
	if h.maxBackoff > 0 && base > h.maxBackoff {
		base = h.maxBackoff
	}
	if h.jitterMax > 0 {
		base += time.Duration(rand.IntN(int(h.jitterMax)))
	}
	return base
}

func sleepContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func parseHydraBuildHTML(html string) string {
	match := statusImgRe.FindStringSubmatch(html)
	if len(match) == 0 {
		return "No data"
	}
	status := match[1]
	if status == "" && len(match) > 2 {
		status = match[2]
	}

	tsMatch := timestampRe.FindStringSubmatch(html)
	if len(tsMatch) > 1 {
		if ts, err := strconv.ParseInt(tsMatch[1], 10, 64); err == nil {
			buildTime := time.Unix(ts, 0)
			if time.Since(buildTime) > 365*24*time.Hour {
				return "No recent data"
			}
		}
	}
	return status
}
