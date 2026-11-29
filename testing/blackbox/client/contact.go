package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	platformv1 "github.com/viettechno/vietgara-proto/apis-go/vietgara/platform/v1"
)

// The contact requests of the website: sent by its function with the shared
// key, and handled by platform staff (G-34).

// ContactRequestInput is what the website's function sends.
type ContactRequestInput struct {
	Name       string `json:"name"`
	GarageName string `json:"garageName,omitempty"`
	Phone      string `json:"phone"`
	Email      string `json:"email,omitempty"`
	Message    string `json:"message,omitempty"`
	Consent    bool   `json:"consent"`
	Locale     string `json:"locale"`
}

// SendContactRequest posts a request as the website's function does and
// returns its id.
func (c *Client) SendContactRequest(ctx context.Context, key, visitorIP string, in ContactRequestInput) (string, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return "", fmt.Errorf("encode contact request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/v1/public/contact-requests", bytes.NewReader(body))
	if err != nil {
		return "", err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Contact-Key", key)
	req.Header.Set("X-Visitor-IP", visitorIP)

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("send contact request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read contact request answer: %w", err)
	}

	if resp.StatusCode != http.StatusAccepted {
		return "", decodeError(resp.StatusCode, raw)
	}

	var out struct {
		ID string `json:"id"`
	}

	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("decode contact request answer: %w", err)
	}

	return out.ID, nil
}

// ListContactRequests lists the requests of a status (unspecified for all).
func (c *Client) ListContactRequests(
	ctx context.Context, status platformv1.ContactRequestStatus, page, pageSize int,
) (*platformv1.ListContactRequestsResponse, error) {
	path := "/api/v1/admin/contact-requests"
	query := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(pageSize)}}

	if status != platformv1.ContactRequestStatus_CONTACT_REQUEST_STATUS_UNSPECIFIED {
		query.Set("status", status.String())
	}

	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}

	return call[platformv1.ListContactRequestsResponse](ctx, c, http.MethodGet, path, nil)
}

// UpdateContactRequest sets a request's status and, when note is not nil,
// its note.
func (c *Client) UpdateContactRequest(
	ctx context.Context, id string, status platformv1.ContactRequestStatus, note *string,
) (*platformv1.ContactRequest, error) {
	return call[platformv1.ContactRequest](ctx, c, http.MethodPatch, "/api/v1/admin/contact-requests/"+url.PathEscape(id),
		&platformv1.UpdateContactRequestRequest{Status: status, Note: note})
}
