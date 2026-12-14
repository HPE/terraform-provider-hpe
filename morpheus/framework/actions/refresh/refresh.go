// (C) Copyright 2026 Hewlett Packard Enterprise Development LP

// Package refresh is what the refresh actions share: the wait and timeout
// settings every refresh action takes, and the poll that waits for the
// appliance to report the sync a refresh starts.
//
// A refresh request only queues the sync; the appliance runs it in the
// background and records the outcome on the object as a status with a
// status date (clouds also record the sync time as lastSync). The poll
// therefore takes a probe of the object before the refresh and waits for a
// later probe that was recorded after it and is not "syncing".
package refresh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	sdk "github.com/HPE/terraform-provider-hpe/internal/sdk/oapigen"
)

// DefaultTimeout is how long an action waits for the sync when timeout is
// not configured; defaultTimeoutText is how the documentation writes it.
const (
	DefaultTimeout     = 10 * time.Minute
	defaultTimeoutText = "10m"
)

// StatusSyncing is the status an object reports while its sync runs.
const StatusSyncing = "syncing"

// StatusError is the status an object reports when its sync failed.
const StatusError = "error"

// WaitAttribute is the schema of the wait attribute every refresh action
// takes; what reports the sync differs per object and is described there.
func WaitAttribute(what string) schema.BoolAttribute {
	return schema.BoolAttribute{
		Optional: true,
		Description: "Whether to wait for the sync the refresh starts to finish before the action completes; " +
			"defaults to true. The action then fails if " + what + " reports an error, and succeeds once it " +
			"reports a status recorded after the refresh.",
		MarkdownDescription: "Whether to wait for the sync the refresh starts to finish before the action completes; " +
			"defaults to `true`. The action then fails if " + what + " reports an error, and succeeds once it " +
			"reports a status recorded after the refresh.",
	}
}

// TimeoutAttribute is the schema of the timeout attribute every refresh
// action takes.
func TimeoutAttribute() schema.StringAttribute {
	return schema.StringAttribute{
		Optional: true,
		Description: "How long to wait for the sync, as a duration such as \"90s\" or \"15m\"; " +
			"defaults to \"" + defaultTimeoutText + "\". Ignored when wait is false.",
		MarkdownDescription: "How long to wait for the sync, as a duration such as `\"90s\"` or `\"15m\"`; " +
			"defaults to `\"" + defaultTimeoutText + "\"`. Ignored when `wait` is false.",
	}
}

// Settings resolves the wait and timeout attributes: wait defaults to true,
// timeout to DefaultTimeout. A timeout that is not a positive duration is an
// error at the attribute.
func Settings(wait types.Bool, timeout types.String) (bool, time.Duration, diag.Diagnostics) {
	var diags diag.Diagnostics

	doWait := wait.IsNull() || wait.IsUnknown() || wait.ValueBool()

	d := DefaultTimeout
	if !timeout.IsNull() && !timeout.IsUnknown() {
		parsed, err := time.ParseDuration(timeout.ValueString())
		if err != nil || parsed <= 0 {
			diags.AddAttributeError(path.Root("timeout"), "invalid timeout",
				fmt.Sprintf("%q is not a positive duration such as \"90s\" or \"15m\"", timeout.ValueString()))

			return doWait, d, diags
		}

		d = parsed
	}

	return doWait, d, diags
}

// Probe is one look at the object's sync state. Zero times are unknown.
type Probe struct {
	Name          string
	Status        string
	StatusMessage string
	StatusDate    time.Time
	LastSync      time.Time
}

// recordedAfter reports whether the probe carries a status or sync recorded
// after the earlier one.
func (p Probe) recordedAfter(before Probe) bool {
	return p.StatusDate.After(before.StatusDate) || p.LastSync.After(before.LastSync)
}

// done reports whether the probe shows a finished sync that started after
// the earlier probe: recorded after it, and not syncing.
func (p Probe) done(before Probe) bool {
	return p.recordedAfter(before) && p.Status != StatusSyncing
}

// Check takes a probe of the object.
type Check func(ctx context.Context) (Probe, error)

// Wait polls check every interval until it shows a sync finished after
// before, the timeout passes, or the context ends; progress is told about
// each poll. It returns the final probe, and an error when the sync did not
// finish in time, could not be observed, or finished with an error status.
func Wait(
	ctx context.Context,
	what string,
	before Probe,
	timeout, interval time.Duration,
	check Check,
	progress func(string),
) (Probe, error) {
	started := time.Now()
	deadline := started.Add(timeout)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		probe, err := check(ctx)
		if err != nil {
			return probe, fmt.Errorf("checking %s: %w", what, err)
		}

		if probe.done(before) {
			if probe.Status == StatusError {
				msg := probe.StatusMessage
				if msg == "" {
					msg = "no message"
				}

				return probe, fmt.Errorf("the sync of %s finished with status %q: %s", what, probe.Status, msg)
			}

			progress(fmt.Sprintf("%s: sync finished after %s (status %s)", what, elapsed(started), probe.Status))

			return probe, nil
		}

		if time.Now().After(deadline) {
			return probe, fmt.Errorf("the sync of %s did not finish within %s (status %q); "+
				"set a longer timeout, or wait = false to not wait for it", what, timeout, probe.Status)
		}

		progress(fmt.Sprintf("%s: waiting for the sync (%s, status %s)", what, elapsed(started), probe.Status))

		select {
		case <-ctx.Done():
			return probe, fmt.Errorf("waiting for the sync of %s: %w", what, ctx.Err())
		case <-ticker.C:
		}
	}
}

func elapsed(since time.Time) string {
	return time.Since(since).Round(time.Second).String()
}

// Envelope is the part of a status response every object shares.
type Envelope struct {
	Success *bool  `json:"success"`
	Msg     string `json:"msg"`
}

// GetJSON performs a GET of path on the appliance through the SDK client's
// transport and decodes the body into target. It is for responses the
// generated client types as a many-way oneOf, where only a few shared fields
// are wanted. An unsuccessful response is an error carrying the appliance's
// message.
func GetJSON(ctx context.Context, client *sdk.APIClient, path string, target any) error {
	return do(ctx, client, http.MethodGet, path, target)
}

// PostJSON performs a POST of path with an empty JSON object as the body,
// through the SDK client's transport, and decodes the body into target when
// target is not nil. It is for operations whose response the generated
// client types as a many-way oneOf (the integration refresh returns the
// integration), where only the outcome is wanted.
func PostJSON(ctx context.Context, client *sdk.APIClient, path string, target any) error {
	return do(ctx, client, http.MethodPost, path, target)
}

func do(ctx context.Context, client *sdk.APIClient, method, path string, target any) error {
	if client == nil {
		return errors.New("nil client")
	}

	cfg := client.GetConfig()
	if cfg == nil || len(cfg.Servers) == 0 || cfg.HTTPClient == nil {
		return errors.New("client has no server URL or HTTP client")
	}

	url := strings.TrimRight(cfg.Servers[0].URL, "/") + path

	var reqBody io.Reader
	if method == http.MethodPost {
		reqBody = strings.NewReader("{}")
	}

	req, err := http.NewRequestWithContext(ctx, method, url, reqBody)
	if err != nil {
		return fmt.Errorf("building the request: %w", err)
	}

	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range cfg.DefaultHeader {
		req.Header.Set(k, v)
	}

	resp, err := cfg.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("%s %s: reading the response: %w", method, path, err)
	}

	var env Envelope
	envelopeOK := json.Unmarshal(body, &env) == nil

	if resp.StatusCode != http.StatusOK || (envelopeOK && env.Success != nil && !*env.Success) {
		msg := env.Msg
		if msg == "" {
			msg = strings.TrimSpace(string(body))
			if len(msg) > 200 {
				msg = msg[:200] + "…"
			}
		}

		return fmt.Errorf("%s %s: HTTP %d: %s", method, path, resp.StatusCode, msg)
	}

	if target == nil {
		return nil
	}

	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("%s %s: decoding the response: %w", method, path, err)
	}

	return nil
}
