package webdav

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
)

// maxVersioned bounds what GetVersion reads: sidecars with a long editing
// history go over the megabyte.
const maxVersioned = 16 << 20

// GetVersion reads a small file with its ETag as the server sends it. A 404
// returns an empty ETag and no error.
func (c *Client) GetVersion(ctx context.Context, href string) (data []byte, etag string, found bool, err error) {
	resp, err := c.doVersion(ctx, http.MethodGet, href, "", "", nil)
	if err != nil {
		return nil, "", false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, "", false, nil
	}
	if resp.StatusCode >= 300 {
		return nil, "", false, statusErr("get", href, resp.Status, resp.StatusCode)
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, maxVersioned+1))
	if err != nil {
		return nil, "", false, err
	}
	if len(data) > maxVersioned {
		return nil, "", false, fmt.Errorf("get %s: over %d bytes", href, maxVersioned)
	}
	return data, resp.Header.Get("ETag"), true, nil
}

// PutVersion replaces a file only if it still has the ETag that GetVersion
// returned, or creates it only if it does not exist when etag is empty. It
// returns the new ETag, and ok=false if the file changed in the meantime.
func (c *Client) PutVersion(ctx context.Context, href, contentType string, body []byte, etag string) (newETag string, ok bool, err error) {
	resp, err := c.doVersion(ctx, http.MethodPut, href, contentType, etag, body)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusPreconditionFailed {
		return "", false, nil
	}
	if resp.StatusCode >= 300 {
		return "", false, statusErr("put", href, resp.Status, resp.StatusCode)
	}
	return resp.Header.Get("ETag"), true, nil
}

func (c *Client) doVersion(ctx context.Context, method, href, contentType, etag string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.FileURL(href), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if method == http.MethodPut {
		req.Header.Set("Content-Type", contentType)
		if etag == "" {
			req.Header.Set("If-None-Match", "*")
		} else {
			req.Header.Set("If-Match", etag)
		}
	}
	c.authorize(req)
	return c.http.Do(req)
}
