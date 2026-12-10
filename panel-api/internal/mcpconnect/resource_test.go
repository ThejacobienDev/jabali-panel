package mcpconnect

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

const testResourceIssuer = "https://panel.example.org"

type resourceListCall struct {
	userID   string
	page     int
	pageSize int
	query    string
}

func resourceTestServer() (*gin.Engine, *[]resourceListCall) {
	g := gin.New()
	var calls []resourceListCall
	RegisterResource(g, testResourceIssuer, func(_ context.Context, token string) (string, bool) {
		switch token {
		case "synthetic-a":
			return "tenant-a", true
		case "synthetic-b":
			return "tenant-b", true
		}
		return "", false
	}, func(_ context.Context, userID string, page, pageSize int, query string) (DomainPage, error) {
		calls = append(calls, resourceListCall{userID, page, pageSize, query})
		if query == "fail.example" {
			return DomainPage{}, errors.New("internal test error that should not be disclosed")
		}
		return DomainPage{Domains: []DomainSummary{{ID: userID, Name: userID + ".example.org", Status: "active"}}, Total: 1}, nil
	})
	return g, &calls
}

func resourceRequest(g *gin.Engine, method, path, token, origin, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, testResourceIssuer+path, strings.NewReader(body))
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	res := httptest.NewRecorder()
	g.ServeHTTP(res, req)
	return res
}

func TestResourceDiscoveryAndAuthentication(t *testing.T) {
	g, calls := resourceTestServer()
	for _, path := range []string{resourceMetadataPath, resourceMetadataPath + resourcePath} {
		res := resourceRequest(g, http.MethodGet, path, "", "", "")
		var metadata struct {
			Resource string   `json:"resource"`
			Issuers  []string `json:"authorization_servers"`
			Scopes   []string `json:"scopes_supported"`
		}
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &metadata) != nil ||
			metadata.Resource != testResourceIssuer+resourcePath || len(metadata.Issuers) != 1 ||
			metadata.Issuers[0] != testResourceIssuer || len(metadata.Scopes) != 1 || metadata.Scopes[0] != domainScope {
			t.Fatalf("unexpected metadata for %q: %d %s", path, res.Code, res.Body.String())
		}
	}
	for _, token := range []string{"", "expired-or-revoked"} {
		res := resourceRequest(g, http.MethodGet, resourcePath, token, "", "")
		challenge := res.Header().Get("WWW-Authenticate")
		if res.Code != http.StatusUnauthorized || !strings.HasPrefix(challenge, "Bearer ") ||
			!strings.Contains(challenge, testResourceIssuer+resourceMetadataPath+resourcePath) {
			t.Fatalf("unexpected challenge for %q: %d %q", token, res.Code, challenge)
		}
	}
	res := resourceRequest(g, http.MethodPost, resourcePath, "synthetic-a", "https://other.example.org", "{}")
	if res.Code != http.StatusForbidden {
		t.Fatalf("allowed another browser origin: %d", res.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "https://other.example.org/mcp", nil)
	res = httptest.NewRecorder()
	g.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden {
		t.Fatalf("allowed a mismatched host: %d", res.Code)
	}
	res = resourceRequest(g, http.MethodPost, resourcePath, "synthetic-a", "", strings.Repeat(" ", maxRequestBodyBytes+1))
	if res.Code != http.StatusRequestEntityTooLarge || len(*calls) != 0 {
		t.Fatalf("unexpected oversized request handling: %d, list calls %d", res.Code, len(*calls))
	}
}

func TestResourceListDomainsUsesOnlyTheBearerOwner(t *testing.T) {
	g, calls := resourceTestServer()
	res := resourceRequest(g, http.MethodPost, resourcePath, "synthetic-a", "",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"serverInfo"`) ||
		res.Header().Get("Mcp-Session-Id") != "" {
		t.Fatalf("unexpected stateless initialization: %d %s", res.Code, res.Body.String())
	}
	res = resourceRequest(g, http.MethodPost, resourcePath, "synthetic-a", "",
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var listing struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Annotations struct {
					ReadOnly bool `json:"readOnlyHint"`
				} `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &listing) != nil ||
		len(listing.Result.Tools) != 1 || listing.Result.Tools[0].Name != "list_domains" ||
		!listing.Result.Tools[0].Annotations.ReadOnly {
		t.Fatalf("unexpected tool list: %d %s", res.Code, res.Body.String())
	}

	res = resourceRequest(g, http.MethodPost, resourcePath, "synthetic-a", testResourceIssuer,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_domains","arguments":{"page":2,"page_size":10,"q":"  sample.org "}}}`)
	var reply struct {
		Result struct {
			StructuredContent struct {
				Domains []map[string]string `json:"domains"`
				Total   int64               `json:"total"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &reply) != nil ||
		len(*calls) != 1 || (*calls)[0] != (resourceListCall{"tenant-a", 2, 10, "sample.org"}) {
		t.Fatalf("unexpected list for tenant A: %d %s, %v", res.Code, res.Body.String(), *calls)
	}
	result := reply.Result.StructuredContent
	if result.Total != 1 || len(result.Domains) != 1 || len(result.Domains[0]) != 3 ||
		result.Domains[0]["id"] != "tenant-a" || result.Domains[0]["name"] != "tenant-a.example.org" ||
		result.Domains[0]["status"] != "active" {
		t.Fatalf("unexpected public domain fields: %#v", result)
	}
	res = resourceRequest(g, http.MethodPost, resourcePath, "synthetic-b", "",
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"list_domains","arguments":{}}}`)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "tenant-b.example.org") ||
		strings.Contains(res.Body.String(), "tenant-a.example.org") ||
		len(*calls) != 2 || (*calls)[1] != (resourceListCall{"tenant-b", 1, 20, ""}) {
		t.Fatalf("unexpected list for tenant B: %d %s, %v", res.Code, res.Body.String(), *calls)
	}
}

func TestResourceRejectsUnexpectedListArguments(t *testing.T) {
	g, calls := resourceTestServer()
	for _, args := range []string{
		`{"page":0}`, `{"page_size":101}`, `{"user_id":"tenant-b"}`,
		`{"page":1.5}`, `{"q":"\u001b"}`,
	} {
		res := resourceRequest(g, http.MethodPost, resourcePath, "synthetic-a", "",
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_domains","arguments":`+args+`}}`)
		if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"isError":true`) {
			t.Fatalf("invalid arguments %s: %d %s", args, res.Code, res.Body.String())
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("accepted invalid list arguments: %v", *calls)
	}
	res := resourceRequest(g, http.MethodPost, resourcePath, "synthetic-a", "",
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_domains","arguments":{"q":"fail.example"}}}`)
	if !strings.Contains(res.Body.String(), "could not list hosted domains") || strings.Contains(res.Body.String(), "internal test error") {
		t.Fatalf("unexpected storage error disclosure: %d %s", res.Code, res.Body.String())
	}
}
