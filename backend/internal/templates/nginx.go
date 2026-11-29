package templates

import (
	"bytes"
	"fmt"
	"text/template"
)

type NginxTemplateData struct {
	Domain               string
	FrontendPath         string
	ListenPort           int
	ProxyEnabled         bool
	ProxyPort            int
	ProxyTarget          string
	FrontendProxyEnabled bool
	FrontendProxyPort    int
}

// nginxTemplate is the original template that handles both frontend and backend
const nginxTemplate = `server {
    listen 80;
    listen [::]:80;
    server_name {{.Domain}};

    # Gzip compression
    gzip on;
    gzip_vary on;
    gzip_min_length 1024;
    gzip_types text/plain text/css application/json application/javascript text/xml application/xml application/xml+rss text/javascript image/svg+xml;

{{- if .FrontendProxyEnabled}}

    # Frontend - reverse proxy to container
    location / {
        proxy_pass http://127.0.0.1:{{.FrontendProxyPort}};
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";

        # Cache static assets
        location ~* \.(js|css|png|jpg|jpeg|gif|ico|svg|woff|woff2|ttf|eot)$ {
            proxy_pass http://127.0.0.1:{{.FrontendProxyPort}};
            expires 30d;
            add_header Cache-Control "public, immutable";
        }
    }
{{- else if .FrontendPath}}

    # Frontend - static files from disk
    location / {
        root {{.FrontendPath}};
        index index.html;
        try_files $uri $uri/ /index.html;

        # Cache static assets
        location ~* \.(js|css|png|jpg|jpeg|gif|ico|svg|woff|woff2|ttf|eot)$ {
            expires 30d;
            add_header Cache-Control "public, immutable";
        }
    }
{{- else if .ProxyEnabled}}
{{- $proxyTarget := .ProxyTarget}}
{{- if eq $proxyTarget ""}}{{$proxyTarget = "127.0.0.1"}}{{- end}}

    # Backend-only deployment - serve the API at the domain root
    location / {
        proxy_pass http://{{$proxyTarget}}:{{.ProxyPort}};
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
    }
{{- end}}

{{- if .ProxyEnabled}}
{{- $proxyTarget := .ProxyTarget}}
{{- if eq $proxyTarget ""}}{{$proxyTarget = "127.0.0.1"}}{{- end}}

    # WebSocket proxy
    location /ws {
        proxy_pass http://{{$proxyTarget}}:{{.ProxyPort}};
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
    }

    # Backend - reverse proxy
    # Strip /api/ prefix so backend receives requests at root paths
    # Example: /api/users -> backend receives /users
    location /api/ {
        proxy_pass http://{{$proxyTarget}}:{{.ProxyPort}}/;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection 'upgrade';
        proxy_set_header Host $host;
        proxy_cache_bypass $http_upgrade;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header CF-Connecting-IP $http_cf_connecting_ip;

        # Timeouts
        proxy_connect_timeout 60s;
        proxy_send_timeout 60s;
        proxy_read_timeout 60s;
    }
{{- end}}

    # Logging
    access_log /var/log/nginx/{{.Domain}}_access.log;
    error_log /var/log/nginx/{{.Domain}}_error.log;
}
`

// frontendTemplate serves only the frontend (static files or proxy)
const frontendTemplate = `server {
    listen 80;
    listen [::]:80;
    server_name {{.Domain}};

    # Gzip compression
    gzip on;
    gzip_vary on;
    gzip_min_length 1024;
    gzip_types text/plain text/css application/json application/javascript text/xml application/xml application/xml+rss text/javascript image/svg+xml;

{{- if .FrontendProxyEnabled}}

    # Frontend - reverse proxy to container
    location / {
        proxy_pass http://127.0.0.1:{{.FrontendProxyPort}};
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";

        # Cache static assets
        location ~* \.(js|css|png|jpg|jpeg|gif|ico|svg|woff|woff2|ttf|eot)$ {
            proxy_pass http://127.0.0.1:{{.FrontendProxyPort}};
            expires 30d;
            add_header Cache-Control "public, immutable";
        }
    }
{{- else if .FrontendPath}}

    # Frontend - static files from disk
    location / {
        root {{.FrontendPath}};
        index index.html;
        try_files $uri $uri/ /index.html;

        # Cache static assets
        location ~* \.(js|css|png|jpg|jpeg|gif|ico|svg|woff|woff2|ttf|eot)$ {
            expires 30d;
            add_header Cache-Control "public, immutable";
        }
    }
{{- end}}

    # Logging
    access_log /var/log/nginx/{{.Domain}}_frontend_access.log;
    error_log /var/log/nginx/{{.Domain}}_frontend_error.log;
}
`

// backendTemplate serves only the backend API routes
const backendTemplate = `server {
    listen 80;
    listen [::]:80;
    server_name {{.Domain}};

    # Gzip compression
    gzip on;
    gzip_vary on;
    gzip_min_length 1024;
    gzip_types text/plain text/css application/json application/javascript text/xml application/xml application/xml+rss text/javascript image/svg+xml;

{{- if .ProxyEnabled}}
{{- $proxyTarget := .ProxyTarget}}
{{- if eq $proxyTarget ""}}{{$proxyTarget = "127.0.0.1"}}{{end}}

    # WebSocket proxy
    location /ws {
        proxy_pass http://{{$proxyTarget}}:{{.ProxyPort}};
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
    }

    # Backend - reverse proxy
    # Strip /api/ prefix so backend receives requests at root paths
    # Example: /api/users -> backend receives /users
    location /api/ {
        proxy_pass http://{{$proxyTarget}}:{{.ProxyPort}}/;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection 'upgrade';
        proxy_set_header Host $host;
        proxy_cache_bypass $http_upgrade;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header CF-Connecting-IP $http_cf_connecting_ip;

        # Timeouts
        proxy_connect_timeout 60s;
        proxy_send_timeout 60s;
        proxy_read_timeout 60s;
    }
{{- end}}

    # Logging
    access_log /var/log/nginx/{{.Domain}}_backend_access.log;
    error_log /var/log/nginx/{{.Domain}}_backend_error.log;
}
`

func RenderNginxConfig(data NginxTemplateData) string {
	tmpl, err := template.New("nginx").Parse(nginxTemplate)
	if err != nil {
		return fmt.Sprintf("# Template error: %v", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Sprintf("# Render error: %v", err)
	}

	return buf.String()
}

func RenderFrontendConfig(data NginxTemplateData) string {
	tmpl, err := template.New("frontend").Parse(frontendTemplate)
	if err != nil {
		return fmt.Sprintf("# Template error: %v", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Sprintf("# Render error: %v", err)
	}

	return buf.String()
}

func RenderBackendConfig(data NginxTemplateData) string {
	tmpl, err := template.New("backend").Parse(backendTemplate)
	if err != nil {
		return fmt.Sprintf("# Template error: %v", err)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Sprintf("# Render error: %v", err)
	}

	return buf.String()
}
