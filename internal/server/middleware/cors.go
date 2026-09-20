package middleware

import (
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/U188/octopus/internal/model"
	"github.com/U188/octopus/internal/op"
	"github.com/U188/octopus/internal/utils/log"
	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
)

// corsWildcardWarned 保证「CORS 配成 * 但处于凭据模式」的告警只打一次，避免每个跨域请求刷屏。
var corsWildcardWarned atomic.Bool

func warnCORSWildcardWithCredentials() {
	if corsWildcardWarned.CompareAndSwap(false, true) {
		log.Warnf("CORS allow-origins is configured as \"*\" but credentials mode is enabled; " +
			"wildcard origin with credentials is refused for security. Configure an explicit origin allowlist.")
	}
}

func Cors() gin.HandlerFunc {
	config := cors.DefaultConfig()
	config.AllowCredentials = true
	config.AllowMethods = []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"}
	// 凭据模式下 Access-Control-Allow-Headers 不能用通配符 "*"（浏览器按字面头名处理，
	// 且通配符永不覆盖 Authorization），必须显式列出允许的请求头。
	config.AllowHeaders = []string{
		"Origin",
		"Content-Type",
		"Content-Length",
		"Accept",
		"Accept-Encoding",
		"Authorization",
		octopusAuthorizationHeader,
		"X-Requested-With",
		"X-Api-Key",
		"Anthropic-Version",
		"Anthropic-Beta",
	}
	config.ExposeHeaders = []string{"Content-Disposition"}
	// CORS 白名单:
	// - 为空: 不允许跨域
	// - 逗号分隔的域名列表: 只允许指定的域名 (如 "https://example.com,https://example2.com")
	//
	// 安全约束: 本服务的 CORS 运行在 AllowCredentials=true 下（跨域请求会携带 Cookie/凭据）。
	// 按 CORS 规范，凭据模式下 Access-Control-Allow-Origin 不允许通配符 "*"（浏览器会拒绝），
	// 且回显任意 Origin + Allow-Credentials 等于允许任意站点携带用户凭据发起跨域请求，是 CSRF/
	// 凭据泄漏脚枪。因此这里显式拒绝 "*" 通配，只按精确白名单放行；配成 "*" 时告警并当作未配置处理。
	config.AllowOriginWithContextFunc = func(c *gin.Context, origin string) bool {
		if isForwardedSameOriginRequest(c, origin) {
			return true
		}
		allowed, err := op.SettingGetString(model.SettingKeyCORSAllowOrigins)
		if err != nil {
			return false
		}
		allowed = strings.TrimSpace(allowed)
		if allowed == "" {
			return false
		}
		if allowed == "*" {
			warnCORSWildcardWithCredentials()
			return false
		}

		origin = strings.TrimSpace(origin)
		if origin == "" {
			return false
		}

		// 提取 origin 的 host 部分用于匹配
		originHost := origin
		if idx := strings.Index(origin, "://"); idx != -1 {
			originHost = origin[idx+3:]
		}
		originHost = strings.TrimRight(originHost, "/")

		for _, item := range strings.Split(allowed, ",") {
			item = strings.TrimSpace(item)
			item = strings.TrimRight(item, "/")
			if item == "" {
				continue
			}
			// 支持完整 origin (https://example.com) 或仅域名 (example.com)
			if item == origin || item == originHost {
				return true
			}
		}
		return false
	}
	return cors.New(config)
}

func isForwardedSameOriginRequest(c *gin.Context, origin string) bool {
	// Fetch Metadata is controlled by the browser. A cross-site page cannot forge
	// same-origin, so it remains reliable when a reverse proxy rewrites Host.
	if strings.EqualFold(strings.TrimSpace(c.GetHeader("Sec-Fetch-Site")), "same-origin") {
		return true
	}

	originURL, err := url.Parse(origin)
	if err != nil || originURL.Host == "" || (originURL.Scheme != "http" && originURL.Scheme != "https") {
		return false
	}
	forwardedProto := firstForwardedValue(c.GetHeader("X-Forwarded-Proto"))
	if forwardedProto != "" && !strings.EqualFold(forwardedProto, originURL.Scheme) {
		return false
	}
	for _, header := range []string{"X-Forwarded-Host", "X-Original-Host"} {
		if host := firstForwardedValue(c.GetHeader(header)); strings.EqualFold(host, originURL.Host) {
			return true
		}
	}
	return false
}

func firstForwardedValue(value string) string {
	value, _, _ = strings.Cut(value, ",")
	return strings.TrimSpace(value)
}
