package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/auth"
	"git.jabali-panel.com/shukivaknin/jabali2/panel-api/internal/ginctx"
	"github.com/gin-gonic/gin"
)

func TestWordPressInstallSafetyGateBeforeDependencies(t *testing.T) {
	result, err := InstallApplication(context.Background(), ApplicationHandlerConfig{}, InstallParams{AppType: "wordpress"})
	if result != nil || err == nil || err.HTTPStatus != http.StatusServiceUnavailable || err.Code != "wordpress_install_unavailable" {
		t.Fatalf("expected unavailable before dependencies, got result=%v error=%v", result, err)
	}
}

func TestLegacyWordPressInstallSafetyGateBeforeBodyAndDependencies(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/", func(c *gin.Context) {
		ginctx.SetClaims(c, &auth.AccessClaims{UserID: "test-user"})
		(&wordPressHandler{}).create(c)
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 before parsing body or calling dependencies, got %d", w.Code)
	}
}
