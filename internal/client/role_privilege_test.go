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
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// privilegeAPI is a fake Galaxy privilege API. pages maps a role ID to the pages its
// privilege list returns; each list request for a page is recorded in listRequests.
type privilegeAPI struct {
	mu           sync.Mutex
	pages        map[string][][]map[string]interface{}
	listRequests []string
	waits        []time.Duration
}

func (a *privilegeAPI) RoundTrip(req *http.Request) (*http.Response, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	respond := func(status int, body interface{}) (*http.Response, error) {
		raw, _ := json.Marshal(body)
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(raw))), Request: req}, nil
	}

	parts := strings.Split(strings.TrimPrefix(req.URL.Path, "/public/api/v1/role/"), "/")
	if len(parts) != 2 {
		return respond(http.StatusNotFound, map[string]interface{}{})
	}
	roleID, action := parts[0], parts[1]

	if req.Method != http.MethodGet {
		// privilege:grant and privilege:revoke
		return respond(http.StatusOK, map[string]interface{}{})
	}
	if action != "privilege" {
		return respond(http.StatusNotFound, map[string]interface{}{})
	}

	a.listRequests = append(a.listRequests, req.URL.RequestURI())
	pages, ok := a.pages[roleID]
	if !ok {
		return respond(http.StatusNotFound, map[string]interface{}{})
	}
	page := 0
	if token := req.URL.Query().Get("pageToken"); token != "" {
		page = int(token[0] - '0')
	}
	body := map[string]interface{}{"result": pages[page]}
	if page+1 < len(pages) {
		body["nextPageToken"] = string(rune('0' + page + 1))
	}
	return respond(http.StatusOK, body)
}

func (a *privilegeAPI) requestCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.listRequests)
}

func privilegeTestClient(api *privilegeAPI) *GalaxyClient {
	c := retryTestClient(api)
	c.retryWait = func(_ context.Context, d time.Duration) error {
		api.waits = append(api.waits, d)
		return nil
	}
	return c
}

func testGrant(entityID, entityKind, privilege string, scope ...string) map[string]interface{} {
	g := map[string]interface{}{
		"entityId":    entityID,
		"entityKind":  entityKind,
		"privilege":   privilege,
		"grantKind":   "Allow",
		"grantOption": false,
	}
	for i, name := range []string{"schemaName", "tableName", "columnName"} {
		if i < len(scope) {
			g[name] = scope[i]
		}
	}
	return g
}

func TestFindRolePrivilegeGrant_ListsRoleOncePerClient(t *testing.T) {
	api := &privilegeAPI{pages: map[string][][]map[string]interface{}{
		"r-1": {
			{testGrant("c-1", "Catalog", "CreateSchema"), testGrant("c-2", "Catalog", "CreateSchema")},
			{testGrant("c-3", "Catalog", "CreateSchema")},
		},
		"r-2": {{testGrant("c-1", "Catalog", "CreateSchema")}},
	}}
	c := privilegeTestClient(api)
	ctx := context.Background()

	for _, entityID := range []string{"c-1", "c-2", "c-3", "c-1"} {
		grant, err := c.FindRolePrivilegeGrant(ctx, "r-1", entityID, "Catalog", "CreateSchema", "Allow", "", "", "")
		if err != nil || grant == nil || grant["entityId"] != entityID {
			t.Fatalf("entity %s: grant = %v, err = %v", entityID, grant, err)
		}
	}
	if got := api.requestCount(); got != 2 {
		t.Fatalf("expected 2 list requests (one per page) for 4 reads, got %d: %v", got, api.listRequests)
	}
	for _, uri := range api.listRequests {
		if !strings.Contains(uri, "pageSize=1000") {
			t.Fatalf("list request missing pageSize=1000: %s", uri)
		}
	}

	// A different role has its own cache entry.
	if grant, err := c.FindRolePrivilegeGrant(ctx, "r-2", "c-1", "Catalog", "CreateSchema", "Allow", "", "", ""); err != nil || grant == nil {
		t.Fatalf("r-2: grant = %v, err = %v", grant, err)
	}
	if got := api.requestCount(); got != 3 {
		t.Fatalf("expected 3 list requests after reading a second role, got %d", got)
	}
}

func TestFindRolePrivilegeGrant_ConcurrentReadsShareOneList(t *testing.T) {
	api := &privilegeAPI{pages: map[string][][]map[string]interface{}{
		"r-1": {{testGrant("c-1", "Catalog", "CreateSchema")}},
	}}
	c := privilegeTestClient(api)

	var wg sync.WaitGroup
	errs := make(chan string, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			grant, err := c.FindRolePrivilegeGrant(context.Background(), "r-1", "c-1", "Catalog", "CreateSchema", "Allow", "", "", "")
			if err != nil || grant == nil {
				errs <- "missing grant"
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
	if got := api.requestCount(); got != 1 {
		t.Fatalf("expected 1 list request for 10 concurrent reads, got %d", got)
	}
}

func TestFindRolePrivilegeGrant_MissBackoffOncePerRole(t *testing.T) {
	api := &privilegeAPI{pages: map[string][][]map[string]interface{}{
		"r-1": {{testGrant("c-1", "Catalog", "CreateSchema")}},
	}}
	c := privilegeTestClient(api)
	ctx := context.Background()

	grant, err := c.FindRolePrivilegeGrant(ctx, "r-1", "c-missing", "Catalog", "CreateSchema", "Allow", "", "", "")
	if err != nil || grant != nil {
		t.Fatalf("grant = %v, err = %v", grant, err)
	}
	// Eventual consistency: the first miss re-lists after 3s and 6s before giving up.
	if got := api.requestCount(); got != 3 {
		t.Fatalf("expected 3 list requests for the first miss, got %d", got)
	}
	if len(api.waits) != 2 || api.waits[0] != 3*time.Second || api.waits[1] != 6*time.Second {
		t.Fatalf("unexpected waits: %v", api.waits)
	}

	// A later miss re-lists once, because the cached list predates the lookup, but
	// does not repeat the backoff.
	if grant, err := c.FindRolePrivilegeGrant(ctx, "r-1", "c-missing-2", "Catalog", "CreateSchema", "Allow", "", "", ""); err != nil || grant != nil {
		t.Fatalf("grant = %v, err = %v", grant, err)
	}
	if got := api.requestCount(); got != 4 {
		t.Fatalf("expected 1 more list request for a later miss, got %d total", got)
	}
	if len(api.waits) != 2 {
		t.Fatalf("expected no further backoff after the list settled, waits = %v", api.waits)
	}

	// Hits never re-list.
	if grant, err := c.FindRolePrivilegeGrant(ctx, "r-1", "c-1", "Catalog", "CreateSchema", "Allow", "", "", ""); err != nil || grant == nil {
		t.Fatalf("grant = %v, err = %v", grant, err)
	}
	if got := api.requestCount(); got != 4 {
		t.Fatalf("expected no list request for a hit, got %d total", got)
	}
}

// A grant that becomes visible after the role's list has settled must still be found:
// absence is never reported from a list requested before the lookup began.
func TestFindRolePrivilegeGrant_FindsGrantVisibleAfterSettledMiss(t *testing.T) {
	api := &privilegeAPI{pages: map[string][][]map[string]interface{}{
		"r-1": {{testGrant("c-1", "Catalog", "CreateSchema")}},
	}}
	c := privilegeTestClient(api)
	ctx := context.Background()

	if grant, err := c.FindRolePrivilegeGrant(ctx, "r-1", "c-missing", "Catalog", "CreateSchema", "Allow", "", "", ""); err != nil || grant != nil {
		t.Fatalf("grant = %v, err = %v", grant, err)
	}

	// c-late becomes visible without going through this client (no invalidation).
	api.mu.Lock()
	api.pages["r-1"] = [][]map[string]interface{}{{testGrant("c-1", "Catalog", "CreateSchema"), testGrant("c-late", "Catalog", "CreateSchema")}}
	api.mu.Unlock()

	grant, err := c.FindRolePrivilegeGrant(ctx, "r-1", "c-late", "Catalog", "CreateSchema", "Allow", "", "", "")
	if err != nil || grant == nil {
		t.Fatalf("expected c-late to be found after the list settled, grant = %v, err = %v", grant, err)
	}
	if got := api.requestCount(); got != 4 {
		t.Fatalf("expected 4 list requests, got %d", got)
	}
}

func TestFindRolePrivilegeGrant_MissingRoleIsNotFound(t *testing.T) {
	api := &privilegeAPI{pages: map[string][][]map[string]interface{}{}}
	c := privilegeTestClient(api)

	_, err := c.FindRolePrivilegeGrant(context.Background(), "r-gone", "c-1", "Catalog", "CreateSchema", "Allow", "", "", "")
	if !IsNotFound(err) {
		t.Fatalf("expected NotFoundError, got %v", err)
	}
}

func TestFindRolePrivilegeGrant_GrantAndRevokeInvalidateCache(t *testing.T) {
	api := &privilegeAPI{pages: map[string][][]map[string]interface{}{
		"r-1": {{testGrant("c-1", "Catalog", "CreateSchema")}},
	}}
	c := privilegeTestClient(api)
	ctx := context.Background()
	find := func(entityID string) map[string]interface{} {
		t.Helper()
		grant, err := c.FindRolePrivilegeGrant(ctx, "r-1", entityID, "Catalog", "CreateSchema", "Allow", "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		return grant
	}
	setGrants := func(grants ...map[string]interface{}) {
		api.mu.Lock()
		defer api.mu.Unlock()
		api.pages["r-1"] = [][]map[string]interface{}{grants}
	}

	if find("c-1") == nil {
		t.Fatal("expected c-1 grant")
	}

	setGrants(testGrant("c-1", "Catalog", "CreateSchema"), testGrant("c-2", "Catalog", "CreateSchema"))
	if _, err := c.CreateRolePrivilegeGrant(ctx, map[string]interface{}{"roleId": "r-1", "entityId": "c-2"}); err != nil {
		t.Fatal(err)
	}
	if find("c-2") == nil {
		t.Fatal("expected c-2 grant to be visible after grant invalidated the cache")
	}
	if got := api.requestCount(); got != 2 {
		t.Fatalf("expected 2 list requests after grant, got %d", got)
	}

	setGrants(testGrant("c-2", "Catalog", "CreateSchema"))
	if err := c.RevokeRolePrivilege(ctx, "r-1", map[string]interface{}{"entityId": "c-1"}); err != nil {
		t.Fatal(err)
	}
	if find("c-2") == nil {
		t.Fatal("expected c-2 grant")
	}
	if got := api.requestCount(); got != 3 {
		t.Fatalf("expected 3 list requests after revoke, got %d", got)
	}
}

func TestFindRolePrivilegeGrant_MatchesEntityKind(t *testing.T) {
	api := &privilegeAPI{pages: map[string][][]map[string]interface{}{
		"r-1": {{
			// Same entityId/privilege/grantKind at three levels. The Table-level grant is
			// listed first so a lookup that ignores entityKind would return it for all three.
			testGrant("c-1", "Column", "Select", "*", "*", "*"),
			testGrant("c-1", "Column", "Select", "s", "t", "secret"),
			testGrant("c-1", "Schema", "Select", "s"),
		}},
		"r-2": {{testGrant("c-1", "Column", "Select", "s", "t", "secret")}},
	}}
	c := privilegeTestClient(api)
	ctx := context.Background()

	tests := []struct {
		name       string
		roleID     string
		entityKind string
		scope      [3]string
		wantKind   string
		wantColumn interface{}
	}{
		{name: "schema grant without scope (import)", roleID: "r-1", entityKind: "Schema", wantKind: "Schema"},
		{name: "column grant with scope", roleID: "r-1", entityKind: "Column", scope: [3]string{"s", "t", "secret"}, wantKind: "Column", wantColumn: "secret"},
		{name: "table grant promoted to column wildcard", roleID: "r-1", entityKind: "Table", wantKind: "Column", wantColumn: "*"},
		{name: "table grant does not match a single-column grant", roleID: "r-2", entityKind: "Table"},
		{name: "catalog grant does not match lower-level grants", roleID: "r-2", entityKind: "Catalog"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			grant, err := c.FindRolePrivilegeGrant(ctx, tt.roleID, "c-1", tt.entityKind, "Select", "Allow", tt.scope[0], tt.scope[1], tt.scope[2])
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantKind == "" {
				if grant != nil {
					t.Fatalf("expected no match, got %v", grant)
				}
				return
			}
			if grant == nil || grant["entityKind"] != tt.wantKind || grant["columnName"] != tt.wantColumn {
				t.Fatalf("expected %s grant with column %v, got %v", tt.wantKind, tt.wantColumn, grant)
			}
		})
	}
}
