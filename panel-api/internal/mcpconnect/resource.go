package mcpconnect

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	domainScope          = "read:domains"
	resourcePath         = "/mcp"
	resourceMetadataPath = "/.well-known/oauth-protected-resource"
	maxRequestBodyBytes  = 32 << 10
)

// DomainSummary is the subset of a hosted domain exposed to the MCP client.
type DomainSummary struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type DomainPage struct {
	Domains []DomainSummary `json:"domains"`
	Total   int64           `json:"total"`
}

type domainListArguments struct {
	Page     *int   `json:"page,omitempty"`
	PageSize *int   `json:"page_size,omitempty"`
	Query    string `json:"q,omitempty"`
}

type resourcePrincipalKey struct{}

// RegisterResource mounts the public MCP metadata and the authenticated
// Streamable HTTP transport. lookup must validate the token against this
// resource and scope before returning the linked account's ID.
func RegisterResource(
	g gin.IRoutes,
	issuer string,
	lookup func(context.Context, string) (string, bool),
	list func(context.Context, string, int, int, string) (DomainPage, error),
) {
	issuer = strings.TrimSuffix(issuer, "/")
	origin, err := url.Parse(issuer)
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" ||
		origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" {
		panic("mcpconnect: OAuth issuer must be an HTTPS origin")
	}
	metadataPath := resourceMetadataPath + resourcePath
	resourceURL := issuer + resourcePath
	metadataHandler := func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"resource":                 resourceURL,
			"authorization_servers":    []string{issuer},
			"scopes_supported":         []string{domainScope},
			"bearer_methods_supported": []string{"header"},
		})
	}
	g.GET(resourceMetadataPath, metadataHandler)
	g.GET(metadataPath, metadataHandler)

	server := mcp.NewServer(&mcp.Implementation{Name: "yaseir", Title: "Yaseir", Version: "1.0.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_domains",
		Title:       "List hosted domains",
		Description: "List the hosted domains belonging to the connected Yaseir account.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		InputSchema: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"page":      map[string]any{"type": "integer", "minimum": 1, "maximum": 1000, "description": "Page number (starts at 1)."},
				"page_size": map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "Number of results per page (defaults to 20)."},
				"q":         map[string]any{"type": "string", "maxLength": 128, "description": "Optional domain search filter."},
			},
		},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args domainListArguments) (*mcp.CallToolResult, DomainPage, error) {
		userID, _ := ctx.Value(resourcePrincipalKey{}).(string)
		if userID == "" {
			return nil, DomainPage{}, errors.New("MCP session is unauthenticated")
		}
		if strings.ContainsFunc(args.Query, unicode.IsControl) {
			return nil, DomainPage{}, errors.New("search filter contains invalid characters")
		}
		page, pageSize := 1, 20
		if args.Page != nil {
			page = *args.Page
		}
		if args.PageSize != nil {
			pageSize = *args.PageSize
		}
		result, err := list(ctx, userID, page, pageSize, strings.TrimSpace(args.Query))
		if err != nil {
			return nil, DomainPage{}, errors.New("could not list hosted domains")
		}
		if result.Domains == nil {
			result.Domains = []DomainSummary{}
		}
		return nil, result, nil
	})
	transport := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		MaxRequestBodyBytes: maxRequestBodyBytes,
		// The reverse proxy may connect over localhost. Exact public Host and
		// Origin validation below protect this publicly mounted handler.
		DisableLocalhostProtection: true,
	})
	g.Any(resourcePath, func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		request := c.Request
		origins := request.Header.Values("Origin")
		if !strings.EqualFold(request.Host, origin.Host) ||
			(len(origins) > 0 && (len(origins) != 1 || origins[0] != issuer)) {
			c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
			return
		}
		token := resourceBearer(request.Header.Values("Authorization"))
		challenge := `Bearer resource_metadata="` + issuer + metadataPath + `", scope="` + domainScope + `"`
		if token == "" {
			c.Header("WWW-Authenticate", challenge)
			c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthenticated"})
			return
		}
		userID, ok := lookup(request.Context(), token)
		if !ok || userID == "" {
			c.Header("WWW-Authenticate", challenge+`, error="invalid_token"`)
			c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid_token"})
			return
		}
		if request.ContentLength > maxRequestBodyBytes {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request_too_large"})
			return
		}
		switch request.Method {
		case http.MethodGet, http.MethodPost, http.MethodDelete:
			ctx := context.WithValue(request.Context(), resourcePrincipalKey{}, userID)
			transport.ServeHTTP(c.Writer, request.WithContext(ctx))
		default:
			c.Header("Allow", http.MethodPost)
			c.Status(http.StatusMethodNotAllowed)
		}
	})
}

func resourceBearer(headers []string) string {
	if len(headers) != 1 {
		return ""
	}
	parts := strings.Fields(headers[0])
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || len(parts[1]) > 4096 {
		return ""
	}
	return parts[1]
}
