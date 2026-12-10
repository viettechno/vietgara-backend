// Package turnstile verifies Cloudflare Turnstile tokens, the captcha of the
// public booking page (Release 14.1, LLD 12.6, D22). It is off when no secret
// is configured, as on the website.
package turnstile

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultVerifyURL is Cloudflare's verification endpoint.
const DefaultVerifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"

const (
	verifyTimeout = 5 * time.Second
	maxReplyBytes = 64 << 10
)

// Verifier checks tokens against the Turnstile API.
type Verifier struct {
	secret string
	url    string
	client *http.Client
}

// New returns a verifier for secret; an empty secret turns the captcha off. An
// empty verifyURL is Cloudflare's.
func New(secret, verifyURL string) *Verifier {
	if verifyURL == "" {
		verifyURL = DefaultVerifyURL
	}

	return &Verifier{secret: secret, url: verifyURL, client: &http.Client{Timeout: verifyTimeout}}
}

// Enabled reports whether a secret is configured.
func (v *Verifier) Enabled() bool { return v != nil && v.secret != "" }

// Verify reports whether token solved the challenge, for the visitor's address
// when it is known. An error means the answer could not be had, not that the
// token is wrong.
func (v *Verifier) Verify(ctx context.Context, token, remoteIP string) (bool, error) {
	form := url.Values{"secret": {v.secret}, "response": {token}}
	if remoteIP != "" {
		form.Set("remoteip", remoteIP)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.url, strings.NewReader(form.Encode()))
	if err != nil {
		return false, fmt.Errorf("turnstile: build request: %w", err)
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := v.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("turnstile: verify: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("turnstile: verify answered %d", resp.StatusCode) //nolint:err113 // a status is the whole error
	}

	var reply struct {
		Success bool `json:"success"`
	}

	if err := json.NewDecoder(io.LimitReader(resp.Body, maxReplyBytes)).Decode(&reply); err != nil {
		return false, fmt.Errorf("turnstile: read answer: %w", err)
	}

	return reply.Success, nil
}
