// Copyright Starburst Data, Inc. All rights reserved.
//
// The source code is the proprietary and confidential information of Starburst Data, Inc. and
// may be used only for reference purposes in connection with the Terraform Registry. All rights,
// title, interest and ownership of the code and any derivatives, updates, upgrades, enhancements
// and modifications thereof remain with Starburst Data, Inc. You are not permitted to distribute,
// disclose, sell, lease, transfer, assign, modify, create derivative works of, or sublicense the
// code, or use the code to create or develop any products or services.

package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"golang.org/x/time/rate"
)

// Client-side rate limits mirror the Cloudflare enforcement in
// infra-automation/global-stack/src/cloudflare/rateLimits.ts.
// All CF rules use mitigationTimeout=0, so 429s never carry a meaningful Retry-After;
// backoff bases are set directly to the CF window durations (10s global, 60s cluster).
const (
	maxRequestRetries      = 5
	backoffBase            = 10 * time.Second
	clusterBackoffBase     = 60 * time.Second // matches CF's cluster mitigationTimeout window exactly
	backoffCap             = 60 * time.Second
	requestRateLimitPerSec = 1.5
	requestBurstLimit      = 10
	clusterRateLimitPerSec = 0.3
	clusterBurstLimit      = 2 // reduced from 5: parallel tests each have separate limiters; smaller burst limits server-side overflow

	// clusterPathPrefix matches CF's 20/60s cluster rate-limit bucket for v1.
	// POST /cluster (create, no trailing ID) falls under the global limiter.
	// Update this constant if v2+ cluster APIs are added.
	clusterPathPrefix = "/public/api/v1/cluster/"

	defaultRequestTimeout = 30 * time.Second
	// SQL check validation waits for a cluster query before returning.
	dataQualityCreateTimeout  = 60 * time.Second
	dataQualityCreatePath     = "/public/api/v1/dataQualityCheck"
	liveTableSchemaUpdatePath = "/public/api/v1/liveTable:schema"
)

func requestTimeout(method, path string) time.Duration {
	if method == http.MethodPost && path == dataQualityCreatePath {
		return dataQualityCreateTimeout
	}
	return defaultRequestTimeout
}

// Rate limiters are package-global so all GalaxyClient instances in a process
// share a single budget. Cloudflare enforces per-IP buckets, so per-instance
// limiters under-count when multiple providers (parallel acceptance tests,
// multi-workspace runs) hit the same edge from one host.
var (
	sharedLimiter        = rate.NewLimiter(rate.Limit(requestRateLimitPerSec), requestBurstLimit)
	sharedClusterLimiter = rate.NewLimiter(rate.Limit(clusterRateLimitPerSec), clusterBurstLimit)
)

type GalaxyClient struct {
	BaseURL         string
	ClientID        string
	ClientSecret    string
	HTTPClient      *http.Client
	ProviderVersion string

	retryWait func(context.Context, time.Duration) error

	tokenMu     sync.RWMutex
	accessToken string
	tokenExpiry time.Time

	// roleMu serializes read-modify-write operations on role grants
	// to prevent concurrent PATCH conflicts (RETRY_SERIALIZABLE errors)
	roleMu sync.Map // map[string]*sync.Mutex

	// rolePrivileges caches each role's directly granted privilege list for the
	// lifetime of the client, so refreshing N grants on a role lists it once
	// instead of N times.
	rolePrivileges sync.Map // map[string]*rolePrivilegeCache
}

type TokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int    `json:"expires_in"`
}

func NewGalaxyClient(baseURL, clientID, clientSecret, providerVersion string) *GalaxyClient {
	return &GalaxyClient{
		BaseURL:         strings.TrimSuffix(baseURL, "/"),
		ClientID:        clientID,
		ClientSecret:    clientSecret,
		ProviderVersion: providerVersion,
		HTTPClient:      &http.Client{},
	}
}

func (c *GalaxyClient) getAccessToken(ctx context.Context) error {
	credentials := base64.StdEncoding.EncodeToString([]byte(c.ClientID + ":" + c.ClientSecret))

	data := url.Values{}
	data.Set("grant_type", "client_credentials")

	tokenCtx, cancel := context.WithTimeout(ctx, defaultRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(tokenCtx, "POST", c.BaseURL+"/oauth/v2/token", strings.NewReader(data.Encode()))
	if err != nil {
		return fmt.Errorf("failed to create token request: %w", err)
	}

	req.Header.Set("Authorization", "Basic "+credentials)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to request token: %w", err)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			// Log the close error but don't override the main error
			tflog.Warn(ctx, "Failed to close response body", map[string]interface{}{
				"error": closeErr.Error(),
			})
		}
	}()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("token request failed with status %d: %s", resp.StatusCode, string(body))
	}

	var tokenResp TokenResponse
	if err := json.NewDecoder(resp.Body).Decode(&tokenResp); err != nil {
		return fmt.Errorf("failed to decode token response: %w", err)
	}

	c.tokenMu.Lock()
	c.accessToken = tokenResp.AccessToken
	c.tokenExpiry = time.Now().Add(time.Duration(tokenResp.ExpiresIn-60) * time.Second) // Subtract 60s for buffer
	c.tokenMu.Unlock()

	return nil
}

func (c *GalaxyClient) ensureValidToken(ctx context.Context) error {
	c.tokenMu.RLock()
	if c.accessToken != "" && time.Now().Before(c.tokenExpiry) {
		c.tokenMu.RUnlock()
		return nil
	}
	c.tokenMu.RUnlock()

	return c.getAccessToken(ctx)
}

func (c *GalaxyClient) doRequest(ctx context.Context, method, path string, body interface{}, result interface{}) error {
	return c.doRequestWithRetry(ctx, method, path, body, result, maxRequestRetries)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *GalaxyClient) waitForRetry(ctx context.Context, d time.Duration) error {
	if c.retryWait != nil {
		return c.retryWait(ctx, d)
	}
	return sleepCtx(ctx, d)
}

// apiPath builds a URL path by PathEscape-ing every dynamic segment. This exists so callers
// can't forget to escape - the Galaxy API accepts a "name=value" lookup form in path params
// (per its OpenAPI spec) and unescaped '=' or other reserved chars produce malformed URLs.
func apiPath(format string, segments ...string) string {
	args := make([]interface{}, len(segments))
	for i, s := range segments {
		args[i] = url.PathEscape(s)
	}
	return fmt.Sprintf(format, args...)
}

// computeRetryBackoff returns exponential backoff with +/-50% jitter anchored to base, capped at backoffCap.
func computeRetryBackoff(attempt int, base time.Duration) time.Duration {
	b := min(base<<attempt, backoffCap)
	return min(b/2+time.Duration(rand.Int63n(int64(b))), backoffCap)
}

func parseRetryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds <= 0 {
			return 0, false
		}
		if seconds > int64(backoffCap/time.Second) {
			return backoffCap + time.Second, true
		}
		return time.Duration(seconds) * time.Second, true
	}
	if date, err := http.ParseTime(value); err == nil && date.After(now) {
		return date.Sub(now), true
	}
	return 0, false
}

func responseRetryDelay(method string, status int, retryAfter string, attempt int, base time.Duration, now time.Time) (time.Duration, bool) {
	delay, hasRetryAfter := parseRetryAfter(retryAfter, now)
	if status != http.StatusTooManyRequests {
		switch method {
		case http.MethodGet, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			return 0, false
		}
		switch status {
		case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		case http.StatusConflict:
			if !hasRetryAfter {
				return 0, false
			}
		default:
			return 0, false
		}
	}
	// Do not retry sooner than a server delay that exceeds our wait budget.
	if delay > backoffCap {
		return 0, false
	}
	return max(computeRetryBackoff(attempt, base), delay), true
}

func (c *GalaxyClient) doRequestWithRetry(ctx context.Context, method, path string, body interface{}, result interface{}, retries int) error {
	if err := c.ensureValidToken(ctx); err != nil {
		if ctx.Err() != nil || retries <= 0 {
			return err
		}
		attempt := maxRequestRetries - retries
		waitTime := computeRetryBackoff(attempt, backoffBase)
		tflog.Warn(ctx, "Encountered retriable error on token fetch, retrying after backoff", map[string]interface{}{
			"error":        err.Error(),
			"wait_time":    waitTime.String(),
			"retries_left": retries - 1,
		})
		if sleepErr := c.waitForRetry(ctx, waitTime); sleepErr != nil {
			return sleepErr
		}
		return c.doRequestWithRetry(ctx, method, path, body, result, retries-1)
	}

	if err := sharedLimiter.Wait(ctx); err != nil {
		return fmt.Errorf("rate limiter wait: %w", err)
	}
	if strings.HasPrefix(path, clusterPathPrefix) {
		if err := sharedClusterLimiter.Wait(ctx); err != nil {
			return fmt.Errorf("cluster rate limiter wait: %w", err)
		}
	}

	var bodyReader io.Reader
	if body != nil {
		jsonBody, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("failed to marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(jsonBody)
	}

	attemptCtx, cancel := context.WithTimeout(ctx, requestTimeout(method, path))
	defer cancel()

	fullURL := c.BaseURL + path
	req, err := http.NewRequestWithContext(attemptCtx, method, fullURL, bodyReader)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	c.tokenMu.RLock()
	req.Header.Set("Authorization", "Bearer "+c.accessToken)
	c.tokenMu.RUnlock()

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")

	// Set User-Agent with provider version for tracking in APM
	userAgent := fmt.Sprintf("terraform-provider-galaxy/%s", c.ProviderVersion)
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		cancel()
		if ctx.Err() != nil || retries <= 0 || method == http.MethodPost || (method == http.MethodPut && path == liveTableSchemaUpdatePath) {
			return fmt.Errorf("request failed: %w", err)
		}
		attempt := maxRequestRetries - retries
		waitTime := computeRetryBackoff(attempt, backoffBase)
		tflog.Warn(ctx, "Encountered retriable error, retrying after backoff", map[string]interface{}{
			"error":        err.Error(),
			"wait_time":    waitTime.String(),
			"retries_left": retries - 1,
			"endpoint":     path,
			"method":       method,
		})
		if sleepErr := c.waitForRetry(ctx, waitTime); sleepErr != nil {
			return sleepErr
		}
		return c.doRequestWithRetry(ctx, method, path, body, result, retries-1)
	}
	responseClosed := false
	closeResponse := func() {
		if responseClosed {
			return
		}
		responseClosed = true
		if closeErr := resp.Body.Close(); closeErr != nil {
			// Log the close error but don't override the main error
			tflog.Warn(ctx, "Failed to close response body", map[string]interface{}{
				"error": closeErr.Error(),
			})
		}
		cancel()
	}
	defer closeResponse()

	// Token expiry: clear cache and retry; the refresh is the fix.
	if (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) && retries > 0 {
		c.tokenMu.Lock()
		c.accessToken = ""
		c.tokenMu.Unlock()

		closeResponse()
		if err := c.waitForRetry(ctx, time.Duration(maxRequestRetries-retries)*time.Second); err != nil {
			return err
		}
		return c.doRequestWithRetry(ctx, method, path, body, result, retries-1)
	}

	if resp.StatusCode == http.StatusTooManyRequests && retries <= 0 {
		return fmt.Errorf("request %s %s rate limited: retry budget exhausted", method, path)
	}

	base := backoffBase
	if resp.StatusCode == http.StatusTooManyRequests && strings.HasPrefix(path, clusterPathPrefix) {
		base = clusterBackoffBase
	}
	retryAllowed := method != http.MethodPut || path != liveTableSchemaUpdatePath || resp.StatusCode < 500
	if waitTime, retry := responseRetryDelay(method, resp.StatusCode, resp.Header.Get("Retry-After"), maxRequestRetries-retries, base, time.Now()); retries > 0 && retry && retryAllowed {
		tflog.Warn(ctx, "Encountered retriable error, retrying after backoff", map[string]interface{}{
			"status_code":  resp.StatusCode,
			"wait_time":    waitTime.String(),
			"retries_left": retries - 1,
			"endpoint":     path,
			"method":       method,
		})
		closeResponse()
		if err := c.waitForRetry(ctx, waitTime); err != nil {
			return err
		}
		return c.doRequestWithRetry(ctx, method, path, body, result, retries-1)
	}

	if resp.StatusCode == http.StatusNotFound {
		bodyBytes, _ := io.ReadAll(resp.Body)
		if len(bodyBytes) > 0 {
			return &NotFoundError{Message: string(bodyBytes)}
		}
		return &NotFoundError{Message: fmt.Sprintf("resource not found: %s", path)}
	}

	if resp.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("API request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	if result != nil && resp.StatusCode != http.StatusNoContent {
		if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
			return fmt.Errorf("failed to decode response: %w", err)
		}
	}

	return nil
}

// NotFoundError represents a 404 response
type NotFoundError struct {
	Message string
}

func (e *NotFoundError) Error() string {
	return e.Message
}

func IsNotFound(err error) bool {
	_, ok := err.(*NotFoundError)
	return ok
}

// GetAllPaginatedResults fetches all paginated results from an API endpoint.
// The path may include query parameters (e.g. "/api/v1/cluster?extended=true").
// This should be used by data sources to automatically handle pagination.
func (c *GalaxyClient) GetAllPaginatedResults(ctx context.Context, path string) ([]interface{}, error) {
	var allResults []interface{}
	pageToken := ""

	for {
		requestPath := path
		if pageToken != "" {
			separator := "?"
			if strings.Contains(path, "?") {
				separator = "&"
			}
			requestPath = fmt.Sprintf("%s%spageToken=%s", requestPath, separator, url.QueryEscape(pageToken))
		}

		var response map[string]interface{}
		err := c.doRequest(ctx, "GET", requestPath, nil, &response)
		if err != nil {
			return nil, err
		}

		// Extract results from the response (API uses "result" field for paginated responses)
		if result, ok := response["result"].([]interface{}); ok {
			allResults = append(allResults, result...)
		}

		// Check if there's a next page
		if nextToken, ok := response["nextPageToken"].(string); ok && nextToken != "" {
			pageToken = nextToken
		} else {
			break
		}
	}

	return allResults, nil
}

// Resource-specific methods

func (c *GalaxyClient) CreateCluster(ctx context.Context, cluster interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/cluster?extended=true", cluster, &result)
	return result, err
}

func (c *GalaxyClient) GetCluster(ctx context.Context, clusterID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/cluster/"+clusterID+"?extended=true", nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateCluster(ctx context.Context, clusterID string, cluster interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", "/public/api/v1/cluster/"+clusterID+"?extended=true", cluster, &result)
	return result, err
}

func (c *GalaxyClient) DeleteCluster(ctx context.Context, clusterID string) error {
	return c.doRequest(ctx, "DELETE", "/public/api/v1/cluster/"+clusterID, nil, nil)
}

func (c *GalaxyClient) CreateUser(ctx context.Context, user interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/user", user, &result)
	return result, err
}

func (c *GalaxyClient) GetUser(ctx context.Context, userID string) (map[string]interface{}, error) {
	// Check if this is an email-based lookup
	if strings.HasPrefix(userID, "email=") {
		email := strings.TrimPrefix(userID, "email=")

		// First, get all users to find the user by email
		allUsers, err := c.ListUsers(ctx)
		if err != nil {
			return nil, err
		}

		for _, user := range allUsers {
			if userEmail, ok := user["email"].(string); ok && userEmail == email {
				return user, nil
			}
		}

		// User not found
		return nil, &NotFoundError{Message: fmt.Sprintf("user with email %s not found", email)}
	}

	// Regular ID-based lookup
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/user/"+userID, nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateUser(ctx context.Context, userID string, user interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", "/public/api/v1/user/"+userID, user, &result)
	return result, err
}

func (c *GalaxyClient) CreateRole(ctx context.Context, role interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/role", role, &result)
	return result, err
}

func (c *GalaxyClient) GetRole(ctx context.Context, roleID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/role/"+roleID, nil, &result)
	return result, err
}

func (c *GalaxyClient) DeleteRole(ctx context.Context, roleID string) error {
	return c.doRequest(ctx, "DELETE", "/public/api/v1/role/"+roleID, nil, nil)
}

func (c *GalaxyClient) CreateServiceAccount(ctx context.Context, account interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/serviceAccount", account, &result)
	return result, err
}

func (c *GalaxyClient) GetServiceAccount(ctx context.Context, accountID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/serviceAccount/"+accountID, nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateServiceAccount(ctx context.Context, accountID string, account interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", "/public/api/v1/serviceAccount/"+accountID, account, &result)
	return result, err
}

func (c *GalaxyClient) DeleteServiceAccount(ctx context.Context, accountID string) error {
	return c.doRequest(ctx, "DELETE", "/public/api/v1/serviceAccount/"+accountID, nil, nil)
}

func (c *GalaxyClient) CreateServiceAccountPassword(ctx context.Context, accountID string, password interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/serviceAccount/"+accountID+"/serviceAccountPassword", password, &result)
	return result, err
}

func (c *GalaxyClient) GetServiceAccountPassword(ctx context.Context, accountID, passwordID string) (map[string]interface{}, error) {
	// The dedicated password GET endpoint is broken on the server side, so we need to
	// get the service account and extract the specific password from the passwords array
	var serviceAccount map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/serviceAccount/"+accountID, nil, &serviceAccount)
	if err != nil {
		return nil, err
	}

	// Extract passwords array
	passwordsRaw, ok := serviceAccount["passwords"]
	if !ok {
		return nil, &NotFoundError{Message: fmt.Sprintf("passwords array not found in service account %s", accountID)}
	}

	passwords, ok := passwordsRaw.([]interface{})
	if !ok {
		return nil, fmt.Errorf("passwords field is not an array in service account %s", accountID)
	}

	// Find the specific password by ID
	for _, passwordRaw := range passwords {
		password, ok := passwordRaw.(map[string]interface{})
		if !ok {
			continue
		}

		// Check both possible ID field names
		pwdID, ok1 := password["serviceAccountPasswordId"].(string)
		if !ok1 {
			pwdID, ok1 = password["id"].(string)
		}

		if ok1 && pwdID == passwordID {
			return password, nil
		}
	}

	return nil, &NotFoundError{Message: fmt.Sprintf("password %s not found in service account %s", passwordID, accountID)}
}

func (c *GalaxyClient) DeleteServiceAccountPassword(ctx context.Context, accountID, passwordID string) error {
	return c.doRequest(ctx, "DELETE", "/public/api/v1/serviceAccount/"+accountID+"/serviceAccountPassword/"+passwordID, nil, nil)
}

// Catalog methods - for all catalog types
func (c *GalaxyClient) CreateCatalog(ctx context.Context, catalogType string, catalog interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	path := fmt.Sprintf("/public/api/v1/catalogType/%s/catalog", catalogType)
	err := c.doRequest(ctx, "POST", path, catalog, &result)
	return result, err
}

func (c *GalaxyClient) GetCatalog(ctx context.Context, catalogType, catalogID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	path := fmt.Sprintf("/public/api/v1/catalogType/%s/catalog/%s", catalogType, catalogID)
	err := c.doRequest(ctx, "GET", path, nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateCatalog(ctx context.Context, catalogType, catalogID string, catalog interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	path := fmt.Sprintf("/public/api/v1/catalogType/%s/catalog/%s", catalogType, catalogID)
	err := c.doRequest(ctx, "PATCH", path, catalog, &result)
	return result, err
}

func (c *GalaxyClient) DeleteCatalog(ctx context.Context, catalogType, catalogID string) error {
	path := fmt.Sprintf("/public/api/v1/catalogType/%s/catalog/%s", catalogType, catalogID)
	return c.doRequest(ctx, "DELETE", path, nil, nil)
}

// Data Product methods
func (c *GalaxyClient) CreateDataProduct(ctx context.Context, product interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/dataProduct", product, &result)
	return result, err
}

func (c *GalaxyClient) GetDataProduct(ctx context.Context, productID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/dataProduct/"+productID, nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateDataProduct(ctx context.Context, productID string, product interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", "/public/api/v1/dataProduct/"+productID, product, &result)
	return result, err
}

func (c *GalaxyClient) DeleteDataProduct(ctx context.Context, productID string) error {
	return c.doRequest(ctx, "DELETE", "/public/api/v1/dataProduct/"+productID, nil, nil)
}

// List operations
func (c *GalaxyClient) ListUsers(ctx context.Context) ([]map[string]interface{}, error) {
	var result struct {
		Result []map[string]interface{} `json:"result"`
	}
	err := c.doRequest(ctx, "GET", "/public/api/v1/user", nil, &result)
	return result.Result, err
}

func (c *GalaxyClient) ListClusters(ctx context.Context) ([]map[string]interface{}, error) {
	var result struct {
		Clusters []map[string]interface{} `json:"clusters"`
	}
	err := c.doRequest(ctx, "GET", "/public/api/v1/cluster?extended=true", nil, &result)
	return result.Clusters, err
}

func (c *GalaxyClient) ListRoles(ctx context.Context) ([]map[string]interface{}, error) {
	var result struct {
		Roles []map[string]interface{} `json:"roles"`
	}
	err := c.doRequest(ctx, "GET", "/public/api/v1/role", nil, &result)
	return result.Roles, err
}

func (c *GalaxyClient) ListServiceAccounts(ctx context.Context) ([]map[string]interface{}, error) {
	var result struct {
		ServiceAccounts []map[string]interface{} `json:"serviceAccounts"`
	}
	err := c.doRequest(ctx, "GET", "/public/api/v1/serviceAccount", nil, &result)
	return result.ServiceAccounts, err
}

func (c *GalaxyClient) ListDataProducts(ctx context.Context) ([]map[string]interface{}, error) {
	var result struct {
		DataProducts []map[string]interface{} `json:"dataProducts"`
	}
	err := c.doRequest(ctx, "GET", "/public/api/v1/dataProduct", nil, &result)
	return result.DataProducts, err
}

// Role Privilege Grant methods
func (c *GalaxyClient) CreateRolePrivilegeGrant(ctx context.Context, grant interface{}) (map[string]interface{}, error) {
	grantMap, ok := grant.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("grant must be a map")
	}

	roleId, ok := grantMap["roleId"].(string)
	if !ok || roleId == "" {
		return nil, fmt.Errorf("roleId is required")
	}

	// Copy map excluding roleId (which goes in URL path, not request body)
	requestBody := make(map[string]interface{})
	for k, v := range grantMap {
		if k != "roleId" {
			requestBody[k] = v
		}
	}

	// Invalidate even on error: a failed response does not prove the grant was not applied.
	defer c.invalidateRolePrivileges()

	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/role/"+roleId+"/privilege:grant", requestBody, &result)
	return result, err
}

func (c *GalaxyClient) RevokeRolePrivilege(ctx context.Context, roleID string, request interface{}) error {
	defer c.invalidateRolePrivileges()

	return c.doRequest(ctx, "POST", "/public/api/v1/role/"+roleID+"/privilege:revoke", request, nil)
}

// Column Mask methods
func (c *GalaxyClient) CreateColumnMask(ctx context.Context, mask interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/columnMask", mask, &result)
	return result, err
}

func (c *GalaxyClient) GetColumnMask(ctx context.Context, maskID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/columnMask/"+maskID, nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateColumnMask(ctx context.Context, maskID string, mask interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", "/public/api/v1/columnMask/"+maskID, mask, &result)
	return result, err
}

func (c *GalaxyClient) DeleteColumnMask(ctx context.Context, maskID string) error {
	return c.doRequest(ctx, "DELETE", "/public/api/v1/columnMask/"+maskID, nil, nil)
}

func (c *GalaxyClient) ListColumnMasks(ctx context.Context) ([]map[string]interface{}, error) {
	var result struct {
		ColumnMasks []map[string]interface{} `json:"columnMasks"`
	}
	err := c.doRequest(ctx, "GET", "/public/api/v1/columnMask", nil, &result)
	return result.ColumnMasks, err
}

// Row Filter methods
func (c *GalaxyClient) CreateRowFilter(ctx context.Context, filter interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/rowFilter", filter, &result)
	return result, err
}

func (c *GalaxyClient) GetRowFilter(ctx context.Context, filterID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/rowFilter/"+filterID, nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateRowFilter(ctx context.Context, filterID string, filter interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", "/public/api/v1/rowFilter/"+filterID, filter, &result)
	return result, err
}

func (c *GalaxyClient) DeleteRowFilter(ctx context.Context, filterID string) error {
	return c.doRequest(ctx, "DELETE", "/public/api/v1/rowFilter/"+filterID, nil, nil)
}

// Tag methods
func (c *GalaxyClient) CreateTag(ctx context.Context, tag interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/tag", tag, &result)
	return result, err
}

func (c *GalaxyClient) GetTag(ctx context.Context, tagID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/tag/"+tagID, nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateTag(ctx context.Context, tagID string, tag interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", "/public/api/v1/tag/"+tagID, tag, &result)
	return result, err
}

func (c *GalaxyClient) DeleteTag(ctx context.Context, tagID string) error {
	return c.doRequest(ctx, "DELETE", "/public/api/v1/tag/"+tagID, nil, nil)
}

// Catalog validation methods
func (c *GalaxyClient) ValidateCatalog(ctx context.Context, catalogType, catalogID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	path := fmt.Sprintf("/public/api/v1/catalogType/%s/catalog/%s/validate", catalogType, catalogID)
	err := c.doRequest(ctx, "GET", path, nil, &result)
	return result, err
}

// Catalog metadata - get catalog by ID from the list of all catalogs
func (c *GalaxyClient) GetCatalogMetadata(ctx context.Context, catalogID string) (map[string]interface{}, error) {
	// Check if this is a name-based lookup
	if strings.HasPrefix(catalogID, "name=") {
		catalogName := strings.TrimPrefix(catalogID, "name=")

		// First, find the catalog by name to get its actual ID
		allCatalogs, err := c.GetAllPaginatedResults(ctx, "/public/api/v1/catalog")
		if err != nil {
			return nil, err
		}

		var actualCatalogID string
		for _, catalogInterface := range allCatalogs {
			if catalogMap, ok := catalogInterface.(map[string]interface{}); ok {
				if name, ok := catalogMap["catalogName"].(string); ok && name == catalogName {
					if id, ok := catalogMap["catalogId"].(string); ok {
						actualCatalogID = id
						break
					}
				}
			}
		}

		if actualCatalogID == "" {
			return nil, fmt.Errorf("resource not found: catalog with name %s not found", catalogName)
		}

		// Now get the metadata using the actual catalog ID
		catalogID = actualCatalogID
	}

	// Call the catalog metadata API endpoint directly
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", fmt.Sprintf("/public/api/v1/catalog/%s/catalogMetadata", catalogID), nil, &result)
	if err != nil {
		return nil, fmt.Errorf("resource not found: catalog with ID %s not found", catalogID)
	}

	return result, nil
}

// List methods for catalogs
func (c *GalaxyClient) ListCatalogs(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/catalog", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListBigqueryCatalogs(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/catalogType/bigquery/catalog", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListCassandraCatalogs(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/catalogType/cassandra/catalog", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListGcsCatalogs(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/catalogType/gcs/catalog", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListMongodbCatalogs(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/catalogType/mongodb/catalog", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListMysqlCatalogs(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/catalogType/mysql/catalog", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListOpensearchCatalogs(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/catalogType/opensearch/catalog", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListPostgresqlCatalogs(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/catalogType/postgresql/catalog", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListRedshiftCatalogs(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/catalogType/redshift/catalog", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListS3Catalogs(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/catalogType/s3/catalog", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListSnowflakeCatalogs(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/catalogType/snowflake/catalog", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListSqlserverCatalogs(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/catalogType/sqlserver/catalog", nil, &result)
	return result, err
}

// Cross Account IAM Role methods
func (c *GalaxyClient) CreateCrossAccountIamRole(ctx context.Context, role interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/crossAccountIamRole", role, &result)
	return result, err
}

func (c *GalaxyClient) GetCrossAccountIamRole(ctx context.Context, aliasName string) (map[string]interface{}, error) {
	// Cross-account IAM roles API doesn't support getting individual roles
	// We need to list all roles and find the one with matching alias name
	allRoles, err := c.ListCrossAccountIamRoles(ctx)
	if err != nil {
		return nil, err
	}

	// Look for the role with matching alias name in the results
	if result, ok := allRoles["result"].([]interface{}); ok {
		for _, roleInterface := range result {
			if roleMap, ok := roleInterface.(map[string]interface{}); ok {
				if roleAliasName, exists := roleMap["aliasName"].(string); exists && roleAliasName == aliasName {
					return roleMap, nil
				}
			}
		}
	}

	// Role not found
	return nil, &NotFoundError{Message: "cross-account IAM role '" + aliasName + "' not found"}
}

func (c *GalaxyClient) UpdateCrossAccountIamRole(ctx context.Context, roleID string, role interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PUT", "/public/api/v1/crossAccountIamRole/"+roleID, role, &result)
	return result, err
}

func (c *GalaxyClient) DeleteCrossAccountIamRole(ctx context.Context, awsIamArn string) error {
	// URL encode the ARN since it contains special characters like : and /
	encodedArn := url.QueryEscape(awsIamArn)
	return c.doRequest(ctx, "DELETE", "/public/api/v1/crossAccountIamRole/"+encodedArn, nil, nil)
}

// List methods for other resources
func (c *GalaxyClient) ListCrossAccountIamRoles(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/crossAccountIamRole", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListRoleGrants(ctx context.Context, roleID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/role/"+roleID+"/rolegrant", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListRolePrivileges(ctx context.Context, roleID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/role/"+roleID+"/privilege", nil, &result)
	return result, err
}

// rolePrivilegePageSize is the page size requested from the privilege list API.
// The API default is 100 rows per page; it accepts larger pages at no extra
// latency, so a larger page cuts the request count for roles with many grants.
const rolePrivilegePageSize = 1000

// RolePrivilegeListPath returns the path that lists a role's privileges. When
// listAllPrivileges is false only directly granted privileges are returned.
func RolePrivilegeListPath(roleID string, listAllPrivileges bool) string {
	path := fmt.Sprintf("/public/api/v1/role/%s/privilege?pageSize=%d", roleID, rolePrivilegePageSize)
	if listAllPrivileges {
		path += "&listAllPrivileges=true"
	}
	return path
}

type rolePrivilegeKey struct {
	entityID  string
	privilege string
	grantKind string
}

// rolePrivilegeCache holds one role's directly granted privileges. mu is held for
// the whole lookup, including the list request, so concurrent reads of grants on
// the same role share a single list.
type rolePrivilegeCache struct {
	mu     sync.Mutex
	loaded bool
	// listedAt is when the request for the cached list was started. A lookup only
	// reports a grant as absent from a list requested after the lookup began.
	listedAt time.Time
	// settled is set once a miss has been re-listed with backoff, so later misses
	// on the same role do not repeat the eventual-consistency wait.
	settled bool
	grants  map[rolePrivilegeKey][]map[string]interface{}
}

func (e *rolePrivilegeCache) reset() {
	e.loaded = false
	e.settled = false
	e.grants = nil
}

func (e *rolePrivilegeCache) load(ctx context.Context, c *GalaxyClient, roleID string) error {
	e.loaded = false
	e.grants = nil
	listedAt := time.Now()
	results, err := c.GetAllPaginatedResults(ctx, RolePrivilegeListPath(roleID, false))
	if err != nil {
		return err
	}

	grants := make(map[rolePrivilegeKey][]map[string]interface{}, len(results))
	for _, r := range results {
		grant, ok := r.(map[string]interface{})
		if !ok {
			continue
		}
		key := rolePrivilegeKey{}
		key.entityID, _ = grant["entityId"].(string)
		key.privilege, _ = grant["privilege"].(string)
		key.grantKind, _ = grant["grantKind"].(string)
		grants[key] = append(grants[key], grant)
	}
	e.grants = grants
	e.listedAt = listedAt
	e.loaded = true
	return nil
}

// invalidateRolePrivileges drops every cached privilege list. All roles are
// dropped rather than just the mutated one because a role can be addressed by
// more than one identifier (its ID or name=value). Grants and revokes run in the
// apply phase, after refresh has finished, so this does not cause re-listing
// during a refresh.
func (c *GalaxyClient) invalidateRolePrivileges() {
	c.rolePrivileges.Range(func(_, value interface{}) bool {
		entry := value.(*rolePrivilegeCache)
		entry.mu.Lock()
		entry.reset()
		entry.mu.Unlock()
		return true
	})
}

// entityKindMatches reports whether a listed grant's entityKind is the one the
// caller holds. The API stores a Table grant as a Column grant on columnName "*",
// so a Table grant in state matches that promoted form.
func entityKindMatches(wanted string, grant map[string]interface{}) bool {
	kind, _ := grant["entityKind"].(string)
	if kind == wanted {
		return true
	}
	if wanted == "Table" && kind == "Column" {
		column, _ := grant["columnName"].(string)
		return column == "*"
	}
	return false
}

// FindRolePrivilegeGrant searches for a specific privilege grant in a role's privilege list.
// The list is fetched once per role and cached on the client; granting or revoking a
// privilege through the client invalidates the cache.
// A grant is only reported as absent from a list requested after the lookup began, so a
// miss against an older cached list re-lists the role once; lookups waiting on the same
// role share that listing. The first miss on a role also re-lists with backoff to handle
// eventual consistency in the list API; that wait happens once per role, not once per
// missing grant.
// entityKind must match the listed grant, allowing for the API's Table→Column promotion.
// Scope fields (schemaName, tableName, columnName) narrow the match when non-empty;
// empty strings are ignored so that imports (which lack scope info) still work.
// Returns the grant map if found, nil if not found after retries, or an error.
// The returned map is shared with other callers and must not be modified.
func (c *GalaxyClient) FindRolePrivilegeGrant(ctx context.Context, roleID, entityID, entityKind, privilege, grantKind, schemaName, tableName, columnName string) (map[string]interface{}, error) {
	// Taken before the lock so lookups queued behind a listing can rely on it.
	lookupStart := time.Now()

	value, _ := c.rolePrivileges.LoadOrStore(roleID, &rolePrivilegeCache{})
	entry := value.(*rolePrivilegeCache)
	entry.mu.Lock()
	defer entry.mu.Unlock()

	key := rolePrivilegeKey{entityID: entityID, privilege: privilege, grantKind: grantKind}
	attempt := 0
	for {
		if !entry.loaded {
			if err := entry.load(ctx, c, roleID); err != nil {
				return nil, err
			}
		}

		for _, grant := range entry.grants[key] {
			if !entityKindMatches(entityKind, grant) {
				continue
			}

			// Match on scope fields when provided (non-empty).
			// The API may promote entityKind (Table→Column) and add columnName,
			// so we only filter on fields the caller actually has.
			if schemaName != "" {
				if gs, _ := grant["schemaName"].(string); gs != schemaName {
					continue
				}
			}
			if tableName != "" {
				if gt, _ := grant["tableName"].(string); gt != tableName {
					continue
				}
			}
			if columnName != "" {
				if gc, _ := grant["columnName"].(string); gc != columnName {
					continue
				}
			}

			return grant, nil
		}

		// The cached list predates this lookup, so the grant may have become
		// visible since. Re-list before concluding anything from its absence.
		if entry.listedAt.Before(lookupStart) {
			entry.loaded = false
			continue
		}

		if entry.settled || attempt >= 2 {
			entry.settled = true
			return nil, nil
		}

		attempt++
		wait := time.Duration(attempt) * 3 * time.Second
		tflog.Debug(ctx, "Grant not yet visible in privilege list, retrying", map[string]interface{}{
			"attempt":    attempt,
			"wait":       wait.String(),
			"roleId":     roleID,
			"entityId":   entityID,
			"entityKind": entityKind,
			"privilege":  privilege,
			"grantKind":  grantKind,
		})
		if err := c.waitForRetry(ctx, wait); err != nil {
			return nil, err
		}
		entry.loaded = false
	}
}

func (c *GalaxyClient) ListTags(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/tag", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListPolicies(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/policy", nil, &result)
	return result, err
}

func (c *GalaxyClient) ListRowFilters(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/policy/rowFilter", nil, &result)
	return result, err
}

// Policy methods
func (c *GalaxyClient) GetPolicy(ctx context.Context, policyID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/policy/"+policyID, nil, &result)
	return result, err
}

func (c *GalaxyClient) CreatePolicy(ctx context.Context, policy interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/policy", policy, &result)
	return result, err
}

func (c *GalaxyClient) UpdatePolicy(ctx context.Context, policyID string, policy interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", "/public/api/v1/policy/"+policyID, policy, &result)
	return result, err
}

func (c *GalaxyClient) DeletePolicy(ctx context.Context, policyID string) error {
	return c.doRequest(ctx, "DELETE", "/public/api/v1/policy/"+policyID, nil, nil)
}

// UpdateRole updates an existing role
func (c *GalaxyClient) UpdateRole(ctx context.Context, roleID string, role interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", "/public/api/v1/role/"+roleID, role, &result)
	return result, err
}

// GetRoleGrants returns the directlyGrantedRoles array from a role
func (c *GalaxyClient) GetRoleGrants(ctx context.Context, roleID string) ([]map[string]interface{}, error) {
	role, err := c.GetRole(ctx, roleID)
	if err != nil {
		return nil, err
	}

	grantsRaw, ok := role["directlyGrantedRoles"].([]interface{})
	if !ok {
		return []map[string]interface{}{}, nil
	}

	grants := make([]map[string]interface{}, 0, len(grantsRaw))
	for _, g := range grantsRaw {
		if gMap, ok := g.(map[string]interface{}); ok {
			grants = append(grants, gMap)
		}
	}
	return grants, nil
}

// UpdateRoleGrants sets the directlyGrantedRoles on a role via PATCH.
// It sanitizes grant objects to only include fields accepted by the UpdateRoleGrantPatch schema.
func (c *GalaxyClient) UpdateRoleGrants(ctx context.Context, roleID string, grants []map[string]interface{}) (map[string]interface{}, error) {
	// Sanitize grants to only include fields from UpdateRoleGrantPatch schema
	sanitized := make([]map[string]interface{}, 0, len(grants))
	for _, g := range grants {
		clean := make(map[string]interface{})
		if v, ok := g["roleId"]; ok {
			clean["roleId"] = v
		}
		if v, ok := g["roleName"]; ok {
			clean["roleName"] = v
		}
		if v, ok := g["adminOption"]; ok {
			clean["adminOption"] = v
		}
		sanitized = append(sanitized, clean)
	}
	body := map[string]interface{}{
		"directlyGrantedRoles": sanitized,
	}

	return c.UpdateRole(ctx, roleID, body)
}

// getRoleMutex returns a per-role mutex, creating one if needed.
func (c *GalaxyClient) getRoleMutex(roleID string) *sync.Mutex {
	mu, _ := c.roleMu.LoadOrStore(roleID, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

// LockRole acquires a per-role mutex to serialize read-modify-write operations.
func (c *GalaxyClient) LockRole(roleID string) {
	c.getRoleMutex(roleID).Lock()
}

// UnlockRole releases the per-role mutex.
func (c *GalaxyClient) UnlockRole(roleID string) {
	if mu, ok := c.roleMu.Load(roleID); ok {
		mu.(*sync.Mutex).Unlock()
	}
}

// UpdateServiceAccountPassword updates a service account password
func (c *GalaxyClient) UpdateServiceAccountPassword(ctx context.Context, passwordID string, password interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PUT", "/public/api/v1/serviceAccount/password/"+passwordID, password, &result)
	return result, err
}

// SQL Job methods
func (c *GalaxyClient) CreateSqlJob(ctx context.Context, sqlJob interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/sqlJob", sqlJob, &result)
	return result, err
}

func (c *GalaxyClient) GetSqlJob(ctx context.Context, sqlJobID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/sqlJob/"+sqlJobID, nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateSqlJob(ctx context.Context, sqlJobID string, sqlJob interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", "/public/api/v1/sqlJob/"+sqlJobID, sqlJob, &result)
	return result, err
}

func (c *GalaxyClient) DeleteSqlJob(ctx context.Context, sqlJobID string) error {
	return c.doRequest(ctx, "DELETE", "/public/api/v1/sqlJob/"+sqlJobID, nil, nil)
}

// SQL Job Status data source
func (c *GalaxyClient) GetSqlJobStatus(ctx context.Context, sqlJobID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/sqlJob/"+sqlJobID+"/sqlJobStatus", nil, &result)
	return result, err
}

// SQL Job History data source
func (c *GalaxyClient) GetSqlJobHistory(ctx context.Context, sqlJobID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/sqlJob/"+sqlJobID+"/sqlJobHistory", nil, &result)
	return result, err
}

// List SQL Jobs data source
func (c *GalaxyClient) ListSqlJobs(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/sqlJob", nil, &result)
	return result, err
}

// Privatelink data sources
func (c *GalaxyClient) GetPrivatelink(ctx context.Context, privatelinkID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/privatelink/"+privatelinkID, nil, &result)
	return result, err
}

func (c *GalaxyClient) ListPrivatelinks(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/privatelink", nil, &result)
	return result, err
}

// Data Quality data sources
func (c *GalaxyClient) GetDataQualitySummary(ctx context.Context, catalogID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	path := fmt.Sprintf("/public/api/v1/catalog/%s/dataQualitySummary", catalogID)
	err := c.doRequest(ctx, "GET", path, nil, &result)
	return result, err
}

func (c *GalaxyClient) ListDataQualitySummaries(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/dataQualitySummary", nil, &result)
	return result, err
}

// Table data source
func (c *GalaxyClient) ListTables(ctx context.Context, catalogID, schemaID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/catalog/%s/schema/%s/table", catalogID, schemaID), nil, &result)
	return result, err
}

func (c *GalaxyClient) GetTable(ctx context.Context, catalogID, schemaID, tableID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/catalog/%s/schema/%s/table/%s", catalogID, schemaID, tableID), nil, &result)
	return result, err
}

// Schema data source
func (c *GalaxyClient) ListSchemas(ctx context.Context, catalogID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/catalog/%s/schema", catalogID), nil, &result)
	return result, err
}

func (c *GalaxyClient) GetSchema(ctx context.Context, catalogID, schemaID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/catalog/%s/schema/%s", catalogID, schemaID), nil, &result)
	return result, err
}

// Column data source
func (c *GalaxyClient) ListColumns(ctx context.Context, catalogID, schemaID, tableID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/catalog/%s/schema/%s/table/%s/column", catalogID, schemaID, tableID), nil, &result)
	return result, err
}

// Cross Account IAM Role Metadatas data source
func (c *GalaxyClient) ListCrossAccountIamRoleMetadatas(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/crossAccountIamRoleMetadata", nil, &result)
	return result, err
}

// Data Quality Check resource
func (c *GalaxyClient) CreateDataQualityCheck(ctx context.Context, check interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/dataQualityCheck", check, &result)
	return result, err
}

func (c *GalaxyClient) GetDataQualityCheck(ctx context.Context, checkID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/dataQualityCheck/%s", checkID), nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateDataQualityCheck(ctx context.Context, checkID string, check interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", apiPath("/public/api/v1/dataQualityCheck/%s", checkID), check, &result)
	return result, err
}

func (c *GalaxyClient) DeleteDataQualityCheck(ctx context.Context, checkID string) error {
	return c.doRequest(ctx, "DELETE", apiPath("/public/api/v1/dataQualityCheck/%s", checkID), nil, nil)
}

// Groups data source
func (c *GalaxyClient) ListGroups(ctx context.Context) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", "/public/api/v1/group", nil, &result)
	return result, err
}

// Usage Example data source
func (c *GalaxyClient) ListUsageExamples(ctx context.Context, dataProductID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/dataProduct/%s/usageExample", dataProductID), nil, &result)
	return result, err
}

// Evaluation data source
func (c *GalaxyClient) GetEvaluation(ctx context.Context, checkID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/dataQualityCheck/%s/evaluation", checkID), nil, &result)
	return result, err
}

// Data Quality Schedule data source
func (c *GalaxyClient) GetDataQualitySchedule(ctx context.Context, catalogID, schemaID, tableID string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/catalog/%s/schema/%s/table/%s/dataQualitySchedule", catalogID, schemaID, tableID), nil, &result)
	return result, err
}

// Usage Example resource CRUD
func (c *GalaxyClient) CreateUsageExample(ctx context.Context, dataProductID string, req interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", apiPath("/public/api/v1/dataProduct/%s/usageExample", dataProductID), req, &result)
	return result, err
}

func (c *GalaxyClient) GetUsageExample(ctx context.Context, dataProductID, usageExampleID string) (map[string]interface{}, error) {
	// There is no per-item GET endpoint for usage examples. List all and filter by ID.
	list, err := c.ListUsageExamples(ctx, dataProductID)
	if err != nil {
		return nil, err
	}
	var resultArr []interface{}
	if items, ok := list["items"].([]interface{}); ok {
		resultArr = items
	} else if arr, ok := list["result"].([]interface{}); ok {
		resultArr = arr
	}
	for _, item := range resultArr {
		if m, ok := item.(map[string]interface{}); ok {
			if id, ok := m["usageExampleId"].(string); ok && id == usageExampleID {
				return m, nil
			}
		}
	}
	return nil, &NotFoundError{Message: fmt.Sprintf("usage example %s not found in data product %s", usageExampleID, dataProductID)}
}

func (c *GalaxyClient) UpdateUsageExample(ctx context.Context, dataProductID, usageExampleID string, req interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", apiPath("/public/api/v1/dataProduct/%s/usageExample/%s", dataProductID, usageExampleID), req, &result)
	return result, err
}

func (c *GalaxyClient) DeleteUsageExample(ctx context.Context, dataProductID, usageExampleID string) error {
	return c.doRequest(ctx, "DELETE", apiPath("/public/api/v1/dataProduct/%s/usageExample/%s", dataProductID, usageExampleID), nil, nil)
}

// Evaluation resource (create triggers evaluation, read-mostly resource)
func (c *GalaxyClient) CreateEvaluation(ctx context.Context, checkID string, req interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", apiPath("/public/api/v1/dataQualityCheck/%s/evaluation", checkID), req, &result)
	return result, err
}

// Data Quality Schedule resource CRUD
func (c *GalaxyClient) CreateDataQualitySchedule(ctx context.Context, catalogID, schemaID, tableID string, req interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", apiPath("/public/api/v1/catalog/%s/schema/%s/table/%s/dataQualitySchedule", catalogID, schemaID, tableID), req, &result)
	return result, err
}

func (c *GalaxyClient) UpdateDataQualitySchedule(ctx context.Context, catalogID, schemaID, tableID, scheduleID string, req interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", apiPath("/public/api/v1/catalog/%s/schema/%s/table/%s/dataQualitySchedule/%s", catalogID, schemaID, tableID, scheduleID), req, &result)
	return result, err
}

func (c *GalaxyClient) DeleteDataQualitySchedule(ctx context.Context, catalogID, schemaID, tableID, scheduleID string) error {
	return c.doRequest(ctx, "DELETE", apiPath("/public/api/v1/catalog/%s/schema/%s/table/%s/dataQualitySchedule/%s", catalogID, schemaID, tableID, scheduleID), nil, nil)
}

// Data Domain resource CRUD
func (c *GalaxyClient) CreateDataDomain(ctx context.Context, domain interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/dataDomain", domain, &result)
	return result, err
}

func (c *GalaxyClient) GetDataDomain(ctx context.Context, id string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/dataDomain/%s", id), nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateDataDomain(ctx context.Context, id string, domain interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", apiPath("/public/api/v1/dataDomain/%s", id), domain, &result)
	return result, err
}

func (c *GalaxyClient) DeleteDataDomain(ctx context.Context, id string) error {
	return c.doRequest(ctx, "DELETE", apiPath("/public/api/v1/dataDomain/%s", id), nil, nil)
}

// Data Domain data source (plural variant is scoped to a data product)
func (c *GalaxyClient) ListDataDomainsByDataProduct(ctx context.Context, dataProductID string) ([]interface{}, error) {
	return c.GetAllPaginatedResults(ctx, apiPath("/public/api/v1/dataProduct/%s/dataDomain", dataProductID))
}

// Live Table resource CRUD
func (c *GalaxyClient) CreateLiveTable(ctx context.Context, table interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/liveTable", table, &result)
	return result, err
}

func (c *GalaxyClient) GetLiveTable(ctx context.Context, id string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/liveTable/%s", id), nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateLiveTableSchema(ctx context.Context, payload interface{}) error {
	return c.doRequest(ctx, "PUT", liveTableSchemaUpdatePath, payload, nil)
}

func (c *GalaxyClient) DeleteLiveTable(ctx context.Context, id string) error {
	return c.doRequest(ctx, "DELETE", apiPath("/public/api/v1/liveTable/%s", id), nil, nil)
}

func (c *GalaxyClient) ListLiveTables(ctx context.Context) ([]interface{}, error) {
	return c.GetAllPaginatedResults(ctx, "/public/api/v1/liveTable")
}

// Kafka Ingest Source resource CRUD
func (c *GalaxyClient) CreateKafkaIngestSource(ctx context.Context, source interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/kafkaIngestSource", source, &result)
	return result, err
}

func (c *GalaxyClient) GetKafkaIngestSource(ctx context.Context, id string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/kafkaIngestSource/%s", id), nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateKafkaIngestSource(ctx context.Context, id string, source interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", apiPath("/public/api/v1/kafkaIngestSource/%s", id), source, &result)
	return result, err
}

func (c *GalaxyClient) DeleteKafkaIngestSource(ctx context.Context, id string) error {
	return c.doRequest(ctx, "DELETE", apiPath("/public/api/v1/kafkaIngestSource/%s", id), nil, nil)
}

func (c *GalaxyClient) ListKafkaIngestSources(ctx context.Context) ([]interface{}, error) {
	return c.GetAllPaginatedResults(ctx, "/public/api/v1/kafkaIngestSource")
}

// Schema Registry resource CRUD
func (c *GalaxyClient) CreateSchemaRegistry(ctx context.Context, registry interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/schemaRegistry", registry, &result)
	return result, err
}

func (c *GalaxyClient) GetSchemaRegistry(ctx context.Context, id string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/schemaRegistry/%s", id), nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateSchemaRegistry(ctx context.Context, id string, registry interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", apiPath("/public/api/v1/schemaRegistry/%s", id), registry, &result)
	return result, err
}

func (c *GalaxyClient) DeleteSchemaRegistry(ctx context.Context, id string) error {
	return c.doRequest(ctx, "DELETE", apiPath("/public/api/v1/schemaRegistry/%s", id), nil, nil)
}

func (c *GalaxyClient) ListSchemaRegistries(ctx context.Context) ([]interface{}, error) {
	return c.GetAllPaginatedResults(ctx, "/public/api/v1/schemaRegistry")
}

func (c *GalaxyClient) ListSchemaRegistrySubjects(ctx context.Context, schemaRegistryID string) ([]interface{}, error) {
	return c.GetAllPaginatedResults(ctx, apiPath("/public/api/v1/schemaRegistry/%s/schemaRegistrySubject", schemaRegistryID))
}

// File Ingest Source resource CRUD
func (c *GalaxyClient) CreateFileIngestSource(ctx context.Context, source interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "POST", "/public/api/v1/fileIngestSource", source, &result)
	return result, err
}

func (c *GalaxyClient) GetFileIngestSource(ctx context.Context, id string) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "GET", apiPath("/public/api/v1/fileIngestSource/%s", id), nil, &result)
	return result, err
}

func (c *GalaxyClient) UpdateFileIngestSource(ctx context.Context, id string, source interface{}) (map[string]interface{}, error) {
	var result map[string]interface{}
	err := c.doRequest(ctx, "PATCH", apiPath("/public/api/v1/fileIngestSource/%s", id), source, &result)
	return result, err
}

func (c *GalaxyClient) DeleteFileIngestSource(ctx context.Context, id string) error {
	return c.doRequest(ctx, "DELETE", apiPath("/public/api/v1/fileIngestSource/%s", id), nil, nil)
}

func (c *GalaxyClient) ListFileIngestSources(ctx context.Context) ([]interface{}, error) {
	return c.GetAllPaginatedResults(ctx, "/public/api/v1/fileIngestSource")
}
