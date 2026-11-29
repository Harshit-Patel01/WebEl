package templates

import (
	"strings"
	"testing"
)

func TestBackendOnlyRootProxy(t *testing.T) {
	cfg := RenderNginxConfig(NginxTemplateData{
		Domain:       "api.webel.test",
		ListenPort:   80,
		ProxyEnabled: true,
		ProxyPort:    8101,
	})
	if !strings.Contains(cfg, "location / {") {
		t.Fatalf("missing root proxy:\n%s", cfg)
	}
	if !strings.Contains(cfg, "proxy_pass http://127.0.0.1:8101;") {
		t.Fatalf("missing proxy target:\n%s", cfg)
	}
	if !strings.Contains(cfg, "location /api/ {") {
		t.Fatalf("missing api proxy:\n%s", cfg)
	}
	if !strings.Contains(cfg, "location /api/ {\n        proxy_pass http://127.0.0.1:8101/;") {
		t.Fatalf("api proxy should strip the /api/ prefix:\n%s", cfg)
	}

	full := RenderNginxConfig(NginxTemplateData{
		Domain:               "demo.webel.test",
		ListenPort:           80,
		ProxyEnabled:         true,
		ProxyPort:            8101,
		FrontendProxyEnabled: true,
		FrontendProxyPort:    8100,
	})
	if strings.Contains(full, "Backend-only deployment") {
		t.Fatalf("fullstack config incorrectly rendered backend root proxy:\n%s", full)
	}
}
