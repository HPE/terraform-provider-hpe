// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

// Package cypherapi calls the Morpheus Cypher API by raw path.
package cypherapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

// The Cypher API addresses a secret by a path that contains slashes
// (/api/cypher/secret/<key>, the key itself often several segments). The
// generated SDK escapes a path parameter, so the slashes go out as %2F, which
// the appliance's servlet container rejects with 400. The three calls are
// therefore made with the SDK's own HTTP client (its auth round-tripper,
// server URL and default headers) and the path written raw, and the responses
// decoded into the SDK's models.

const maxBody = 1 << 20

// rawCall issues method on /api/cypher/<cypherPath> with the JSON body (nil
// for none) and decodes a 2xx response into out. It returns the response (for
// the status) and a non-nil error for a transport failure or a non-2xx
// status, the latter carrying Morpheus's message.
func Call(
	ctx context.Context,
	client *sdk.APIClient,
	method, cypherPath, query string,
	body, out any,
) (*http.Response, error) {
	cfg := client.GetConfig()
	if cfg == nil || len(cfg.Servers) == 0 || cfg.HTTPClient == nil {
		return nil, errors.New("the API client has no server URL or HTTP client")
	}

	full := strings.TrimRight(cfg.Servers[0].URL, "/") + "/api/cypher/" + cypherPath
	if query != "" {
		full += "?" + query
	}

	var payload io.Reader

	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encoding the request: %w", err)
		}

		payload = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, full, payload)
	if err != nil {
		return nil, fmt.Errorf("building the request: %w", err)
	}

	req.Header.Set("Accept", "application/json")

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	for k, v := range cfg.DefaultHeader {
		req.Header.Set(k, v)
	}

	resp, err := cfg.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, cypherPath, err)
	}

	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return resp, fmt.Errorf("%s %s: reading the response: %w", method, cypherPath, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, fmt.Errorf("%s %s: HTTP %d: %s", method, cypherPath, resp.StatusCode, excerpt(raw))
	}

	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp, fmt.Errorf("%s %s: decoding the response: %w", method, cypherPath, err)
		}
	}

	return resp, nil
}

// excerpt is the start of a response body for an error message: Morpheus's
// JSON msg when there is one, the first line of anything else.
func excerpt(raw []byte) string {
	var env struct {
		Msg    string `json:"msg"`
		Errors any    `json:"errors"`
	}

	if json.Unmarshal(raw, &env) == nil && env.Msg != "" {
		return env.Msg
	}

	s := strings.TrimSpace(string(raw))
	if i := strings.IndexByte(s, '\n'); i > 0 {
		s = s[:i]
	}

	if len(s) > 200 {
		s = s[:200] + "…"
	}

	return s
}
