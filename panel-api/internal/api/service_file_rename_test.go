package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/auth"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/ginctx"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/models"
)

func TestServiceFileRenameRouteBinding(t *testing.T) {
	rev := strings.Repeat("a", 64)
	body := `{"path":"ypanel-demo-files/start.txt","new_name":"end.txt","revision":"` + rev + `"}`
	for _, test := range []struct {
		name, owner, body, reply string
		want, calls              int
	}{
		{"bound owner", "user1", body, `{"status":200,"path":"ypanel-demo-files/end.txt","revision":"` + rev + `"}`, 200, 1},
		{"wrong owner", "user2", body, "", 404, 0},
		{"missing revision", "user1", `{"path":"ypanel-demo-files/start.txt","new_name":"end.txt"}`, "", 400, 0},
		{"explicit target path", "user1", strings.TrimSuffix(body, "}") + `,"target_path":"elsewhere.txt"}`, "", 400, 0},
		{"ambiguous readback", "user1", body, `{"status":503}`, 503, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, domains, users := wpUserAndDomain()
			domains.domains["domain1"].IsEnabled = true
			domains.domains["domain1"].OwnershipStatus = models.OwnershipVerified
			ag := &mockAgent{callFn: func(_ context.Context, cmd string, input any) (json.RawMessage, error) {
				if cmd != "service.files" {
					t.Fatalf("wrong native operation")
				}
				p := input.(map[string]any)
				if p["action"] != "rename" || p["user_id"] != "user1" || p["username"] != "alice" ||
					p["domain"] != "example.com" || p["doc_root"] != "/home/alice/domains/example.com/public_html" ||
					p["path"] != "ypanel-demo-files/start.txt" || p["new_name"] != "end.txt" || p["revision"] != rev {
					t.Fatal("rename did not use the expected owned path")
				}
				return json.RawMessage(test.reply), nil
			}}
			gin.SetMode(gin.TestMode)
			r := gin.New()
			v1 := r.Group("/api/v1", func(c *gin.Context) {
				ginctx.SetClaims(c, &auth.AccessClaims{UserID: test.owner})
				c.Next()
			})
			RegisterDomainPathBrowseRoutes(v1, DomainPathBrowseConfig{Domains: domains, Users: users, Agent: ag})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/domains/domain1/files/rename", strings.NewReader(test.body)))
			if w.Code != test.want || ag.callCount != test.calls {
				t.Fatalf("status %d, Agent calls %d", w.Code, ag.callCount)
			}
			if test.want == 200 && w.Body.String() != test.reply {
				t.Fatal("successful rename proof does not match")
			}
		})
	}
}
