package middleware

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	dbpkg "github.com/U188/octopus/internal/db"
	"github.com/U188/octopus/internal/model"
	"github.com/U188/octopus/internal/op"
	"github.com/gin-gonic/gin"
)

func TestCorsAllowsProxyRewrittenSameOriginRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(Cors())
	router.POST("/login", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	tests := []struct {
		name    string
		headers map[string]string
	}{
		{
			name: "fetch metadata same origin",
			headers: map[string]string{
				"Origin":         "https://example.ms.fun",
				"Sec-Fetch-Site": "same-origin",
			},
		},
		{
			name: "forwarded host same origin",
			headers: map[string]string{
				"Origin":            "https://example.ms.fun",
				"X-Forwarded-Host":  "example.ms.fun",
				"X-Forwarded-Proto": "https",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://internal:7860/login", nil)
			for key, value := range tt.headers {
				req.Header.Set(key, value)
			}
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)
			if resp.Code != http.StatusOK {
				t.Fatalf("expected proxy same-origin request to pass, status=%d", resp.Code)
			}
		})
	}
}

func TestCorsRejectsCrossSiteRequestWithoutAllowlist(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(Cors())
	router.POST("/login", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, "http://internal:7860/login", nil)
	req.Header.Set("Origin", "https://attacker.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("X-Forwarded-Host", "example.ms.fun")
	req.Header.Set("X-Forwarded-Proto", "https")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)
	if resp.Code != http.StatusForbidden {
		t.Fatalf("expected cross-site request to be rejected, status=%d", resp.Code)
	}
}

// setupCORSSettingCache 初始化设置缓存并把 CORS 白名单设为给定值，返回可用的 gin 引擎。
func setupCORSSettingCache(t *testing.T, allowOrigins string) *gin.Engine {
	t.Helper()
	if err := dbpkg.InitDB("sqlite", filepath.Join(t.TempDir(), "cors-test.db"), false); err != nil {
		t.Fatalf("init db: %v", err)
	}
	t.Cleanup(func() { _ = dbpkg.Close() })
	if err := op.InitCache(); err != nil {
		t.Fatalf("init cache: %v", err)
	}
	if err := op.SettingSetString(model.SettingKeyCORSAllowOrigins, allowOrigins); err != nil {
		t.Fatalf("set cors allow origins: %v", err)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(Cors())
	router.POST("/login", func(c *gin.Context) { c.Status(http.StatusOK) })
	return router
}

// TestCorsRejectsWildcardOriginWithCredentials 验证凭据模式下即便白名单配成 "*"，
// 跨站来源仍被拒绝，不会回显任意 Origin + Allow-Credentials。
func TestCorsRejectsWildcardOriginWithCredentials(t *testing.T) {
	router := setupCORSSettingCache(t, "*")

	req := httptest.NewRequest(http.MethodPost, "http://internal:7860/login", nil)
	req.Header.Set("Origin", "https://attacker.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusForbidden {
		t.Fatalf("expected wildcard+credentials cross-site request to be rejected, status=%d", resp.Code)
	}
	if got := resp.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("expected no Access-Control-Allow-Origin echoed, got %q", got)
	}
}

// TestCorsAllowsExplicitAllowlistedOrigin 验证精确白名单的跨站来源仍可放行。
func TestCorsAllowsExplicitAllowlistedOrigin(t *testing.T) {
	router := setupCORSSettingCache(t, "https://trusted.example")

	req := httptest.NewRequest(http.MethodPost, "http://internal:7860/login", nil)
	req.Header.Set("Origin", "https://trusted.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusOK {
		t.Fatalf("expected allowlisted cross-site request to pass, status=%d", resp.Code)
	}
	if got := resp.Header().Get("Access-Control-Allow-Origin"); got != "https://trusted.example" {
		t.Fatalf("expected echoed allowlisted origin, got %q", got)
	}
}
