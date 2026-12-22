package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Nil settings are omitted. An explicit false or empty group selection must reach the API.
type SSOSyncUpdate struct {
	LoginEnabled    *bool     `json:"loginEnabled,omitempty"`
	AutoSyncEnabled *bool     `json:"autoSyncEnabled,omitempty"`
	RoleSyncEnabled *bool     `json:"roleSyncEnabled,omitempty"`
	Groups          *[]string `json:"groups,omitempty"`
	SyncNow         bool      `json:"syncNow"`
}

type SSOSync struct {
	ProviderID      string `json:"providerId"`
	ProviderType    string `json:"providerType"`
	LoginEnabled    *bool  `json:"loginEnabled"`
	AutoSyncEnabled *bool  `json:"autoSyncEnabled"`
	RoleSyncEnabled *bool  `json:"roleSyncEnabled"`
	Groups          []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"groups"`
}

func (c *Client) ReadSSOSync(ctx context.Context, id string) (*SSOSync, error) {
	return c.ssoSync(ctx, "read", id, nil)
}

func (c *Client) UpdateSSOSync(ctx context.Context, id string, update SSOSyncUpdate) (*SSOSync, error) {
	return c.ssoSync(ctx, "update", id, &update)
}

func (c *Client) DeleteSSOSync(ctx context.Context, id string) error {
	_, err := c.ssoSync(ctx, "delete", id, nil)
	return err
}

func (c *Client) ssoSync(ctx context.Context, operation, id string, update *SSOSyncUpdate) (*SSOSync, error) {
	if strings.TrimSpace(id) == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
		return nil, errors.New("invalid SSO integration ID")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	method := http.MethodPost
	if operation == "read" {
		method = http.MethodGet
	}
	var body bytes.Buffer
	if update != nil {
		if err := json.NewEncoder(&body).Encode(update); err != nil {
			return nil, err
		}
	}
	endpoint := fmt.Sprintf("%s/terraform/sso-sync/%s/%s", c.workspaceURL, operation, url.PathEscape(id))
	req, err := http.NewRequestWithContext(ctx, method, endpoint, &body)
	if err != nil {
		return nil, errors.New("invalid Adaptive workspace URL")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.do(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("could not %s SSO sync settings: %w", operation, err)
	}
	defer resp.Body.Close()

	decoder := json.NewDecoder(io.LimitReader(resp.Body, 8<<20))
	switch resp.StatusCode {
	case http.StatusNotFound:
		var failure struct{ Error string }
		if operation != "update" && decoder.Decode(&failure) == nil && failure.Error == "sso provider not found" {
			return nil, nil
		}
		return nil, errors.New("check that the SSO integration exists and the Adaptive server supports SSO sync settings")
	case http.StatusConflict:
		return nil, errors.New("an SSO sync is already running, retry when it finishes")
	case http.StatusBadRequest:
		return nil, errors.New("check the SSO provider type, group IDs and login settings")
	case http.StatusOK:
	default:
		return nil, fmt.Errorf("could not %s SSO sync settings (HTTP %d)", operation, resp.StatusCode)
	}
	if operation == "delete" {
		var deleted struct{ ID string }
		if decoder.Decode(&deleted) != nil || deleted.ID != id {
			return nil, errors.New("could not confirm SSO group selection removal")
		}
		return nil, nil
	}
	var result SSOSync
	if decoder.Decode(&result) != nil || result.ProviderID != id || result.ProviderType == "" ||
		result.LoginEnabled == nil || result.AutoSyncEnabled == nil || result.RoleSyncEnabled == nil || result.Groups == nil {
		return nil, errors.New("invalid or mismatched SSO sync response")
	}
	return &result, nil
}
