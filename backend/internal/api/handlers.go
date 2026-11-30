package api

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/opendeploy/opendeploy/internal/auth"
	"github.com/opendeploy/opendeploy/internal/exec"
	"github.com/opendeploy/opendeploy/internal/services"
	"github.com/opendeploy/opendeploy/internal/state"
)

// --- Auth handlers ---

type authHandlers struct {
	auth *auth.Auth
}

func (h *authHandlers) login(w http.ResponseWriter, r *http.Request) {
	// Keyed on the TCP peer, not a client-supplied header.
	key := r.RemoteAddr
	if host, _, err := net.SplitHostPort(key); err == nil {
		key = host
	}
	if !h.auth.LoginAllowed(key) {
		respondError(w, http.StatusTooManyRequests, "too many failed login attempts, try again later")
		return
	}

	var body struct {
		Password string `json:"password"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if !h.auth.ValidatePassword(body.Password) {
		h.auth.RecordLoginFailure(key)
		respondError(w, http.StatusUnauthorized, "invalid password")
		return
	}

	h.auth.ClearLoginFailures(key)

	token, err := h.auth.GenerateToken()
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}

	h.auth.SetSessionCookie(w, token)
	respondOK(w, map[string]string{"status": "authenticated"})
}

func (h *authHandlers) setupPassword(w http.ResponseWriter, r *http.Request) {
	if h.auth.IsPasswordSet() {
		respondError(w, http.StatusConflict, "password already set, use change-password instead")
		return
	}

	var body struct {
		Password string `json:"password"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if err := h.auth.SetPassword(body.Password); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	token, err := h.auth.GenerateToken()
	if err != nil {
		respondError(w, http.StatusInternalServerError, "failed to generate token")
		return
	}

	h.auth.SetSessionCookie(w, token)
	respondOK(w, map[string]string{"status": "password_set"})
}

func (h *authHandlers) changePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !h.auth.ValidatePassword(body.CurrentPassword) {
		respondError(w, http.StatusUnauthorized, "current password is incorrect")
		return
	}
	if err := h.auth.SetPassword(body.NewPassword); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Rotate the signing key so sessions minted under the old password cannot
	// outlive it. Leaves the caller logged out; the cookie is cleared below.
	if err := h.auth.RotateJWTSecret(); err != nil {
		respondError(w, http.StatusInternalServerError, "password changed but session rotation failed: "+err.Error())
		return
	}
	h.auth.ClearSessionCookie(w)
	respondOK(w, map[string]string{"status": "password_changed"})
}

func (h *authHandlers) logout(w http.ResponseWriter, r *http.Request) {
	h.auth.ClearSessionCookie(w)
	respondOK(w, map[string]string{"status": "logged_out"})
}

func (h *authHandlers) status(w http.ResponseWriter, r *http.Request) {
	authenticated := false
	// Check if user has a valid session cookie
	cookie, err := r.Cookie("opendeploy_session")
	if err == nil && h.auth.ValidateToken(cookie.Value) {
		authenticated = true
	}
	// Also check Authorization header
	if !authenticated {
		authHeader := r.Header.Get("Authorization")
		if authHeader != "" {
			tokenString := strings.TrimPrefix(authHeader, "Bearer ")
			if h.auth.ValidateToken(tokenString) {
				authenticated = true
			}
		}
	}

	respondOK(w, map[string]interface{}{
		"password_set":  h.auth.IsPasswordSet(),
		"authenticated": authenticated,
	})
}

// --- WiFi handlers ---

type wifiHandlers struct {
	service *services.WifiService
}

func (h *wifiHandlers) scanNetworks(w http.ResponseWriter, r *http.Request) {
	networks, err := h.service.ScanNetworks(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if networks == nil {
		networks = []services.WifiNetwork{}
	}
	respondOK(w, networks)
}

func (h *wifiHandlers) getStatus(w http.ResponseWriter, r *http.Request) {
	status, err := h.service.GetStatus(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, status)
}

func (h *wifiHandlers) connect(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SSID     string `json:"ssid"`
		Password string `json:"password"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.SSID == "" {
		respondError(w, http.StatusBadRequest, "SSID is required")
		return
	}

	result, err := h.service.Connect(r.Context(), body.SSID, body.Password, "")
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]interface{}{
		"success": result.Success,
		"job_id":  result.JobID,
	})
}

func (h *wifiHandlers) disconnect(w http.ResponseWriter, r *http.Request) {
	if err := h.service.Disconnect(r.Context()); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "disconnected"})
}

func (h *wifiHandlers) updatePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SSID     string `json:"ssid"`
		Password string `json:"password"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.SSID == "" || body.Password == "" {
		respondError(w, http.StatusBadRequest, "ssid and password are required")
		return
	}

	if err := h.service.UpdatePassword(body.SSID, body.Password); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "updated"})
}

func (h *wifiHandlers) deleteSavedNetwork(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SSID string `json:"ssid"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.SSID == "" {
		respondError(w, http.StatusBadRequest, "ssid is required")
		return
	}

	if err := h.service.DeleteSavedNetwork(body.SSID); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "deleted"})
}

func (h *wifiHandlers) getSavedNetworks(w http.ResponseWriter, r *http.Request) {
	networks, err := h.service.GetSavedNetworks()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if networks == nil {
		networks = []state.SavedWifiNetwork{}
	}
	respondOK(w, networks)
}

// getCFToken extracts the Cloudflare API token/key from request headers or query
func getCFToken(r *http.Request) string {
	if token := r.Header.Get("X-CF-API-Token"); token != "" {
		return token
	}
	if token := r.Header.Get("X-CF-API-Key"); token != "" {
		return token
	}
	if auth := r.Header.Get("CF-Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	return r.URL.Query().Get("token")
}

// --- Tunnel handlers ---

type tunnelHandlers struct {
	service *services.TunnelService
}

func (h *tunnelHandlers) validateToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	cfAPI := services.NewCloudflareAPI(body.Token)
	tokenResult, err := cfAPI.VerifyToken(r.Context())
	if err != nil {
		respondError(w, http.StatusUnauthorized, err.Error())
		return
	}

	respondOK(w, map[string]interface{}{
		"valid":  tokenResult.Status == "active",
		"status": tokenResult.Status,
	})
}

func (h *tunnelHandlers) listAccounts(w http.ResponseWriter, r *http.Request) {
	token := getCFToken(r)
	if token == "" {
		respondError(w, http.StatusBadRequest, "token query parameter or header required")
		return
	}

	cfAPI := services.NewCloudflareAPI(token)
	accounts, err := cfAPI.ListAccounts(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, accounts)
}

func (h *tunnelHandlers) listZones(w http.ResponseWriter, r *http.Request) {
	token := getCFToken(r)
	if token == "" {
		respondError(w, http.StatusBadRequest, "token query parameter or header required")
		return
	}

	cfAPI := services.NewCloudflareAPI(token)
	zones, err := cfAPI.ListZones(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, zones)
}

func (h *tunnelHandlers) createTunnel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		APIToken   string `json:"api_token"`
		AccountID  string `json:"account_id"`
		ZoneID     string `json:"zone_id"`
		Subdomain  string `json:"subdomain"`
		Domain     string `json:"domain"`
		TunnelName string `json:"tunnel_name"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if body.APIToken == "" || body.AccountID == "" || body.ZoneID == "" || body.Subdomain == "" || body.Domain == "" {
		respondError(w, http.StatusBadRequest, "api_token, account_id, zone_id, subdomain, and domain are required")
		return
	}

	if body.TunnelName == "" {
		body.TunnelName = "opendeploy-tunnel"
	}

	req := services.TunnelSetupRequest{
		APIToken:   body.APIToken,
		AccountID:  body.AccountID,
		ZoneID:     body.ZoneID,
		Subdomain:  body.Subdomain,
		Domain:     body.Domain,
		TunnelName: body.TunnelName,
	}

	info, err := h.service.SetupTunnel(r.Context(), req)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, info)
}

func (h *tunnelHandlers) getStatus(w http.ResponseWriter, r *http.Request) {
	info, err := h.service.GetStatus(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, info)
}

func (h *tunnelHandlers) verifyAndCleanup(w http.ResponseWriter, r *http.Request) {
	apiKey := getCFToken(r)

	if err := h.service.VerifyAndCleanupTunnel(r.Context(), apiKey); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "verified"})
}

func (h *tunnelHandlers) restart(w http.ResponseWriter, r *http.Request) {
	if err := h.service.RestartTunnel(r.Context()); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "restarted"})
}

func (h *tunnelHandlers) stopLocalTunnel(w http.ResponseWriter, r *http.Request) {
	if err := h.service.StopLocalTunnel(r.Context()); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "local tunnel stopped"})
}

func (h *tunnelHandlers) deleteTunnel(w http.ResponseWriter, r *http.Request) {
	apiKey := getCFToken(r)
	if apiKey == "" {
		respondError(w, http.StatusBadRequest, "Cloudflare API token header is required")
		return
	}

	if err := h.service.DeleteTunnel(r.Context(), apiKey); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "deleted"})
}

func (h *tunnelHandlers) listRoutes(w http.ResponseWriter, r *http.Request) {
	routes, err := h.service.ListRoutes(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if routes == nil {
		routes = []state.TunnelRoute{}
	}
	respondOK(w, routes)
}

func (h *tunnelHandlers) createRoute(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Hostname    string `json:"hostname"`
		ZoneID      string `json:"zone_id"`
		LocalScheme string `json:"local_scheme"`
		LocalPort   int    `json:"local_port"`
		PathPrefix  string `json:"path_prefix"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if body.Hostname == "" || body.ZoneID == "" || body.LocalPort == 0 {
		respondError(w, http.StatusBadRequest, "hostname, zone_id, and local_port are required")
		return
	}

	if body.LocalScheme == "" {
		body.LocalScheme = "http"
	}

	apiKey := getCFToken(r)
	if apiKey == "" {
		respondError(w, http.StatusBadRequest, "Cloudflare API token header is required")
		return
	}

	route := &state.TunnelRoute{
		Hostname:    body.Hostname,
		ZoneID:      body.ZoneID,
		LocalScheme: body.LocalScheme,
		LocalPort:   body.LocalPort,
		PathPrefix:  body.PathPrefix,
	}

	if err := h.service.AddRoute(r.Context(), apiKey, route); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, route)
}

func (h *tunnelHandlers) updateRoute(w http.ResponseWriter, r *http.Request) {
	routeID := chi.URLParam(r, "id")
	if routeID == "" {
		respondError(w, http.StatusBadRequest, "route id is required")
		return
	}

	var body map[string]interface{}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Check if hostname is being changed (not allowed)
	if _, ok := body["hostname"]; ok {
		respondError(w, http.StatusBadRequest, "hostname cannot be changed, delete and recreate the route instead")
		return
	}

	if err := h.service.UpdateRoute(r.Context(), routeID, body); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "updated"})
}

func (h *tunnelHandlers) deleteRoute(w http.ResponseWriter, r *http.Request) {
	routeID := chi.URLParam(r, "id")
	if routeID == "" {
		respondError(w, http.StatusBadRequest, "route id is required")
		return
	}

	apiKey := getCFToken(r)
	if apiKey == "" {
		respondError(w, http.StatusBadRequest, "Cloudflare API token header is required")
		return
	}

	if err := h.service.DeleteRoute(r.Context(), apiKey, routeID); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "deleted"})
}

func (h *tunnelHandlers) reorderRoutes(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OrderedIDs []string `json:"ordered_ids"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if len(body.OrderedIDs) == 0 {
		respondError(w, http.StatusBadRequest, "ordered_ids is required")
		return
	}

	if err := h.service.ReorderRoutes(r.Context(), body.OrderedIDs); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "reordered"})
}

func (h *tunnelHandlers) checkPort(w http.ResponseWriter, r *http.Request) {
	portStr := chi.URLParam(r, "port")
	if portStr == "" {
		respondError(w, http.StatusBadRequest, "port is required")
		return
	}

	port, err := strconv.Atoi(portStr)
	if err != nil {
		respondError(w, http.StatusBadRequest, "invalid port number")
		return
	}

	listening, err := h.service.CheckPortListening(r.Context(), port)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]interface{}{
		"port":      port,
		"listening": listening,
	})
}

func (h *tunnelHandlers) verifyDNS(w http.ResponseWriter, r *http.Request) {
	routeID := chi.URLParam(r, "id")
	if routeID == "" {
		respondError(w, http.StatusBadRequest, "route id is required")
		return
	}

	apiKey := getCFToken(r)
	if apiKey == "" {
		respondError(w, http.StatusBadRequest, "Cloudflare API token header is required")
		return
	}

	verified, err := h.service.VerifyDNSRecord(r.Context(), apiKey, routeID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]interface{}{
		"route_id": routeID,
		"verified": verified,
	})
}

func (h *tunnelHandlers) detectDrift(w http.ResponseWriter, r *http.Request) {
	apiKey := getCFToken(r)
	if apiKey == "" {
		respondError(w, http.StatusBadRequest, "Cloudflare API token header is required")
		return
	}

	result, err := h.service.DetectConfigDrift(r.Context(), apiKey)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, result)
}

func (h *tunnelHandlers) getStoredZones(w http.ResponseWriter, r *http.Request) {
	apiKey := getCFToken(r)
	if apiKey == "" {
		respondError(w, http.StatusBadRequest, "Cloudflare API token header is required")
		return
	}

	zones, err := h.service.GetZonesFromStoredToken(r.Context(), apiKey)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, zones)
}

func (h *tunnelHandlers) listAllTunnels(w http.ResponseWriter, r *http.Request) {
	apiKey := getCFToken(r)
	if apiKey == "" {
		respondError(w, http.StatusBadRequest, "Cloudflare API token header is required")
		return
	}

	tunnels, err := h.service.ListAllTunnels(r.Context(), apiKey)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, tunnels)
}

func (h *tunnelHandlers) stopRemoteTunnel(w http.ResponseWriter, r *http.Request) {
	accountID := chi.URLParam(r, "accountId")
	tunnelID := chi.URLParam(r, "tunnelId")

	if accountID == "" || tunnelID == "" {
		respondError(w, http.StatusBadRequest, "account_id and tunnel_id are required")
		return
	}

	apiKey := getCFToken(r)
	if apiKey == "" {
		respondError(w, http.StatusBadRequest, "Cloudflare API token header is required")
		return
	}

	if err := h.service.StopRemoteTunnel(r.Context(), apiKey, accountID, tunnelID); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "tunnel deleted"})
}

// adoptTunnel is a handler to adopt an existing Cloudflare tunnel into OpenDeploy management
func (h *tunnelHandlers) adoptTunnel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TunnelID    string              `json:"tunnel_id"`
		TunnelToken string              `json:"tunnel_token"`
		AccountID   string              `json:"account_id"`
		ZoneID      string              `json:"zone_id"`
		TunnelName  string              `json:"tunnel_name"`
		Routes      []state.TunnelRoute `json:"routes"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if req.TunnelID == "" || req.TunnelToken == "" || req.AccountID == "" {
		respondError(w, http.StatusBadRequest, "tunnel_id, tunnel_token, and account_id are required")
		return
	}

	if err := h.service.AdoptTunnelWithToken(r.Context(), req.TunnelID, req.TunnelToken, req.AccountID, req.ZoneID, req.TunnelName, req.Routes); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "tunnel adopted successfully"})
}

// --- Project/Deploy handlers ---

type deployHandlers struct {
	service        *services.DeployService
	db             *state.DB
	cleanupService *services.CleanupService
}

func (h *deployHandlers) listProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := h.db.ListProjects()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if projects == nil {
		projects = []state.Project{}
	}
	respondOK(w, projects)
}

func (h *deployHandlers) createProject(w http.ResponseWriter, r *http.Request) {
	var p state.Project
	if err := parseBody(r, &p); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if p.Name == "" || p.RepoURL == "" {
		respondError(w, http.StatusBadRequest, "name and repo_url are required")
		return
	}
	if p.Branch == "" {
		p.Branch = "main"
	}
	if p.EnvVars == "" {
		p.EnvVars = "{}"
	}

	// Check for existing project with same repo URL, branch, and working directory
	existing, err := h.db.GetProjectByRepoAndBranch(p.RepoURL, p.Branch)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if existing != nil {
		// Allow multiple projects from same repo if they have different working directories
		if existing.WorkingDirectory == p.WorkingDirectory {
			respondError(w, http.StatusConflict, "A project with this repository URL, branch, and working directory already exists. Please use a different working directory or delete the existing project first.")
			return
		}
	}

	if err := h.db.CreateProject(&p); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondJSON(w, http.StatusCreated, p)
}

func (h *deployHandlers) getProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	p, err := h.db.GetProject(id)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if p == nil {
		respondError(w, http.StatusNotFound, "project not found")
		return
	}
	respondOK(w, p)
}

func (h *deployHandlers) updateProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	existing, err := h.db.GetProject(id)
	if err != nil || existing == nil {
		respondError(w, http.StatusNotFound, "project not found")
		return
	}

	var update state.Project
	if err := parseBody(r, &update); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	update.ID = id
	if update.Name == "" {
		update.Name = existing.Name
	}
	if update.RepoURL == "" {
		update.RepoURL = existing.RepoURL
	}
	if update.Branch == "" {
		update.Branch = existing.Branch
	}

	if err := h.db.UpdateProject(&update); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, update)
}

func (h *deployHandlers) deleteProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	// Use cleanup service for comprehensive deletion
	if err := h.cleanupService.DeleteProject(r.Context(), id); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "deleted"})
}

func (h *deployHandlers) triggerDeploy(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	p, err := h.db.GetProject(id)
	if err != nil || p == nil {
		respondError(w, http.StatusNotFound, "project not found")
		return
	}

	// Parse optional deploy options from request body
	var opts *services.DeployOptions
	if r.ContentLength > 0 {
		var body struct {
			Domain            string `json:"domain"`
			ZoneID            string `json:"zone_id"`
			ManualDomain      bool   `json:"manual_domain"`
			EnableNginx       *bool  `json:"enable_nginx"`
			AttachToProjectID string `json:"attach_to_project_id"`
			HostPort          int    `json:"host_port"`
		}
		if err := parseBody(r, &body); err == nil {
			opts = &services.DeployOptions{
				Domain:            body.Domain,
				ZoneID:            body.ZoneID,
				ManualDomain:      body.ManualDomain,
				AttachToProjectID: body.AttachToProjectID,
				HostPort:          body.HostPort,
			}
			// Default enable_nginx to true when domain is provided
			if body.EnableNginx != nil {
				opts.EnableNginx = *body.EnableNginx
			} else if body.Domain != "" || body.AttachToProjectID != "" {
				opts.EnableNginx = true
			}
		}
	}

	deployID, err := h.service.DeployWithOptions(r.Context(), p, opts)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondJSON(w, http.StatusAccepted, map[string]string{
		"deploy_id": deployID,
		"status":    "running",
	})
}

func (h *deployHandlers) listDeploys(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	deploys, err := h.db.ListDeploysByProject(id)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if deploys == nil {
		deploys = []state.Deploy{}
	}

	// Enrich with container port mappings for backend deploys
	response := make([]map[string]interface{}, len(deploys))
	for i, d := range deploys {
		deployMap := map[string]interface{}{
			"id":             d.ID,
			"project_id":     d.ProjectID,
			"status":         d.Status,
			"commit_hash":    d.CommitHash,
			"commit_message": d.CommitMessage,
			"commit_author":  d.CommitAuthor,
			"started_at":     d.StartedAt,
			"ended_at":       d.EndedAt,
			"exit_code":      d.ExitCode,
			"log_path":       d.LogPath,
			"output_path":    d.OutputPath,
			"framework":      d.Framework,
			"is_backend":     d.IsBackend,
			"build_duration": d.BuildDuration,
		}

		if d.IsBackend {
			containers, err := h.db.ListContainersByProject(d.ProjectID)
			if err == nil && containers != nil {
				deployMap["containers"] = containers
				// For backward compatibility, also include port_mappings from first container
				if len(containers) > 0 {
					deployMap["port_mappings"] = containers[0].PortMappings
				}
			}
		}

		response[i] = deployMap
	}

	respondOK(w, response)
}

func (h *deployHandlers) getDeploy(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "deployId")
	d, err := h.db.GetDeploy(id)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if d == nil {
		respondError(w, http.StatusNotFound, "deploy not found")
		return
	}

	// Enrich with container port mapping if backend
	response := map[string]interface{}{
		"id":             d.ID,
		"project_id":     d.ProjectID,
		"status":         d.Status,
		"commit_hash":    d.CommitHash,
		"commit_message": d.CommitMessage,
		"commit_author":  d.CommitAuthor,
		"started_at":     d.StartedAt,
		"ended_at":       d.EndedAt,
		"exit_code":      d.ExitCode,
		"log_path":       d.LogPath,
		"output_path":    d.OutputPath,
		"framework":      d.Framework,
		"is_backend":     d.IsBackend,
		"build_duration": d.BuildDuration,
	}

	if d.IsBackend {
		containers, err := h.db.ListContainersByProject(d.ProjectID)
		if err == nil && containers != nil {
			response["containers"] = containers
			// For backward compatibility, also include port_mappings from first container
			if len(containers) > 0 {
				response["port_mappings"] = containers[0].PortMappings
			}
		}
	}

	respondOK(w, response)
}

func (h *deployHandlers) rebuildProject(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	p, err := h.db.GetProject(id)
	if err != nil || p == nil {
		respondError(w, http.StatusNotFound, "project not found")
		return
	}

	deployID, err := h.service.Rebuild(r.Context(), p)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondJSON(w, http.StatusAccepted, map[string]string{
		"deploy_id": deployID,
		"status":    "rebuilding",
	})
}

// --- Nginx handlers ---

type nginxHandlers struct {
	service *services.NginxService
	db      *state.DB
}

func (h *nginxHandlers) listSites(w http.ResponseWriter, r *http.Request) {
	sites, err := h.db.ListNginxSites()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if sites == nil {
		sites = []state.NginxSite{}
	}
	respondOK(w, sites)
}

func (h *nginxHandlers) createSite(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Domain       string `json:"domain"`
		ProjectID    string `json:"project_id"`
		FrontendPath string `json:"frontend_path"`
		ProxyEnabled bool   `json:"proxy_enabled"`
		ProxyPort    int    `json:"proxy_port"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Generate nginx config
	configContent := h.service.GenerateConfig(services.NginxSiteConfig{
		Domain:       body.Domain,
		FrontendPath: body.FrontendPath,
		ListenPort:   80,
		ProxyEnabled: body.ProxyEnabled,
		ProxyPort:    body.ProxyPort,
	})

	// Write config
	if err := h.service.WriteConfig(body.Domain, configContent); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Save to DB
	site := &state.NginxSite{
		ProjectID:  body.ProjectID,
		Domain:     body.Domain,
		ConfigPath: body.Domain,
		IsActive:   true,
	}
	if err := h.db.CreateNginxSite(site); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondJSON(w, http.StatusCreated, map[string]interface{}{
		"site":   site,
		"config": configContent,
	})
}

func (h *nginxHandlers) updateSite(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	existing, err := h.db.GetNginxSite(id)
	if err != nil || existing == nil {
		respondError(w, http.StatusNotFound, "site not found")
		return
	}

	var body struct {
		Domain       string `json:"domain"`
		FrontendPath string `json:"frontend_path"`
		ProxyEnabled bool   `json:"proxy_enabled"`
		ProxyPort    int    `json:"proxy_port"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	configContent := h.service.GenerateConfig(services.NginxSiteConfig{
		Domain:       body.Domain,
		FrontendPath: body.FrontendPath,
		ListenPort:   80,
		ProxyEnabled: body.ProxyEnabled,
		ProxyPort:    body.ProxyPort,
	})

	if err := h.service.WriteConfig(body.Domain, configContent); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	existing.Domain = body.Domain
	existing.ConfigPath = body.Domain
	if err := h.db.UpdateNginxSite(existing); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]interface{}{
		"site":   existing,
		"config": configContent,
	})
}

func (h *nginxHandlers) deleteSite(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	existing, _ := h.db.GetNginxSite(id)
	if existing != nil {
		for _, name := range []string{existing.Domain, "frontend-" + existing.Domain, "backend-" + existing.Domain} {
			_ = h.service.DeleteConfigFile(name)
		}
		if res, err := h.service.TestConfig(r.Context()); err == nil && res.Success {
			_ = h.service.Reload(r.Context())
		}
	}
	if err := h.db.DeleteNginxSite(id); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "deleted"})
}

func (h *nginxHandlers) testConfig(w http.ResponseWriter, r *http.Request) {
	result, err := h.service.TestConfig(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, result)
}

func (h *nginxHandlers) reload(w http.ResponseWriter, r *http.Request) {
	if err := h.service.Reload(r.Context()); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "reloaded"})
}

func (h *nginxHandlers) getLogs(w http.ResponseWriter, r *http.Request) {
	lines := 100
	if q := r.URL.Query().Get("lines"); q != "" {
		if n, err := strconv.Atoi(q); err == nil {
			lines = n
		}
	}

	entries, err := h.service.GetAccessLog(lines)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, entries)
}

func (h *nginxHandlers) listConfigFiles(w http.ResponseWriter, r *http.Request) {
	files, err := h.service.ListConfigFiles()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if files == nil {
		files = []services.NginxFileInfo{}
	}
	respondOK(w, files)
}

func (h *nginxHandlers) readConfigFile(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	content, err := h.service.ReadConfigFile(name)
	if err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	respondOK(w, map[string]string{"name": name, "content": content})
}

func (h *nginxHandlers) writeConfigFile(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	var body struct {
		Content string `json:"content"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.Content == "" {
		respondError(w, http.StatusBadRequest, "content is required")
		return
	}
	if err := h.service.WriteConfigFile(name, body.Content); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "saved"})
}

func (h *nginxHandlers) deleteConfigFile(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if err := h.service.DeleteConfigFile(name); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "deleted"})
}

func (h *nginxHandlers) enableSite(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if err := h.service.EnableSite(name); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "enabled"})
}

func (h *nginxHandlers) disableSite(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if err := h.service.DisableSite(name); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "disabled"})
}

// --- System handlers ---

type systemHandlers struct {
	service *services.SystemService
	db      *state.DB
}

func (h *systemHandlers) getStats(w http.ResponseWriter, r *http.Request) {
	stats, err := h.service.GetStats()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, stats)
}

func (h *systemHandlers) getInfo(w http.ResponseWriter, r *http.Request) {
	info, err := h.service.GetInfo()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, info)
}

// publicSetupStateKeys are the only setup_state keys the dashboard may read.
// setup_state also holds jwt_secret, the JWT signing key: returning the whole
// table let any client forge admin sessions. Add keys here deliberately.
var publicSetupStateKeys = []string{"lan_access_only"}

func (h *systemHandlers) getSetupState(w http.ResponseWriter, r *http.Request) {
	states, err := h.db.GetAllSetupStates()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	safe := make(map[string]string, len(publicSetupStateKeys))
	for _, k := range publicSetupStateKeys {
		if v, ok := states[k]; ok {
			safe[k] = v
		}
	}
	respondOK(w, safe)
}

// writableSetupStateKeys mirrors publicSetupStateKeys: POST may only set keys
// the dashboard is allowed to see, so jwt_secret cannot be overwritten.
var writableSetupStateKeys = publicSetupStateKeys

func (h *systemHandlers) setSetupState(w http.ResponseWriter, r *http.Request) {
	var req map[string]string
	if err := parseBody(r, &req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	for k, v := range req {
		if !containsString(writableSetupStateKeys, k) {
			respondError(w, http.StatusForbidden, "setup state key not writable: "+k)
			return
		}
		if err := h.db.SetSetupState(k, v); err != nil {
			respondError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	respondOK(w, map[string]string{"status": "ok"})
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// --- Services handlers ---

type servicesHandlers struct {
	system *services.SystemService
	runner *exec.Runner
}

func (h *servicesHandlers) listServices(w http.ResponseWriter, r *http.Request) {
	statuses, err := h.system.GetAllServiceStatuses()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, statuses)
}

func (h *servicesHandlers) getService(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	status, err := h.system.GetServiceStatus(name)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, status)
}

func (h *servicesHandlers) startService(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if err := h.system.StartService(r.Context(), name); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "started"})
}

func (h *servicesHandlers) restartService(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	_, err := h.system.RestartService(r.Context(), name, "")
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "restarted"})
}

func (h *servicesHandlers) stopService(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if err := h.system.StopService(r.Context(), name); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "stopped"})
}

func (h *servicesHandlers) getServiceLogs(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	lines := 100
	if q := r.URL.Query().Get("lines"); q != "" {
		if n, err := strconv.Atoi(q); err == nil {
			lines = n
		}
	}

	entries, err := h.system.GetJournalLogs(name, lines)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, entries)
}

// --- Jobs handlers ---

type jobHandlers struct {
	db     *state.DB
	runner *exec.Runner
}

func (h *jobHandlers) getJob(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	j, err := h.db.GetJob(id)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if j == nil {
		respondError(w, http.StatusNotFound, "job not found")
		return
	}
	respondOK(w, j)
}

func (h *jobHandlers) cancelJob(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := h.runner.Cancel(id); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "cancelled"})
}

func (h *jobHandlers) listJobs(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if q := r.URL.Query().Get("limit"); q != "" {
		if n, err := strconv.Atoi(q); err == nil {
			limit = n
		}
	}

	jobs, err := h.db.ListJobs(limit)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if jobs == nil {
		jobs = []state.Job{}
	}
	respondOK(w, jobs)
}

// suppress unused import warning
var _ = json.Marshal

// --- Environment Variables handlers ---

type envHandlers struct {
	db *state.DB
}

// --- Internet Check handlers ---

type internetHandlers struct {
	service *services.InternetService
}

func (h *internetHandlers) runChecks(w http.ResponseWriter, r *http.Request) {
	checks, err := h.service.RunChecks(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, checks)
}

// --- Environment Variables handlers ---

func (h *envHandlers) listEnvVars(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "id")
	vars, err := h.db.ListEnvVariables(projectID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if vars == nil {
		vars = []state.EnvVariable{}
	}
	// Mask secret values in response
	for i := range vars {
		if vars[i].IsSecret {
			vars[i].Value = "••••••••"
		}
	}
	respondOK(w, vars)
}

func (h *envHandlers) createEnvVar(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "id")
	var body struct {
		Key      string `json:"key"`
		Value    string `json:"value"`
		IsSecret bool   `json:"is_secret"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.Key == "" || body.Value == "" {
		respondError(w, http.StatusBadRequest, "key and value are required")
		return
	}

	envVar := &state.EnvVariable{
		ProjectID: projectID,
		Key:       body.Key,
		Value:     body.Value,
		IsSecret:  body.IsSecret,
	}
	if err := h.db.CreateEnvVariable(envVar); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if envVar.IsSecret {
		envVar.Value = "••••••••"
	}
	respondJSON(w, http.StatusCreated, envVar)
}

func (h *envHandlers) updateEnvVar(w http.ResponseWriter, r *http.Request) {
	envID := chi.URLParam(r, "envId")
	existing, err := h.db.GetEnvVariable(envID)
	if err != nil || existing == nil {
		respondError(w, http.StatusNotFound, "env variable not found")
		return
	}

	var body struct {
		Key      *string `json:"key"`
		Value    *string `json:"value"`
		IsSecret *bool   `json:"is_secret"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if body.Key != nil {
		existing.Key = *body.Key
	}
	if body.Value != nil {
		existing.Value = *body.Value
	}
	if body.IsSecret != nil {
		existing.IsSecret = *body.IsSecret
	}

	if err := h.db.CreateEnvVariable(existing); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if existing.IsSecret {
		existing.Value = "••••••••"
	}
	respondOK(w, existing)
}

func (h *envHandlers) deleteEnvVar(w http.ResponseWriter, r *http.Request) {
	envID := chi.URLParam(r, "envId")
	if err := h.db.DeleteEnvVariable(envID); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "deleted"})
}

func (h *envHandlers) bulkImport(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "id")
	var body struct {
		Content  string `json:"content"`
		IsSecret bool   `json:"is_secret"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Parse .env format: KEY=VALUE lines, skip comments and empty lines
	lines := strings.Split(body.Content, "\n")
	count := 0
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])
		// Remove surrounding quotes
		if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') ||
			(value[0] == '\'' && value[len(value)-1] == '\'')) {
			value = value[1 : len(value)-1]
		}

		envVar := &state.EnvVariable{
			ProjectID: projectID,
			Key:       key,
			Value:     value,
			IsSecret:  body.IsSecret,
		}
		if err := h.db.CreateEnvVariable(envVar); err != nil {
			respondError(w, http.StatusInternalServerError, err.Error())
			return
		}
		count++
	}

	respondOK(w, map[string]interface{}{
		"status":   "imported",
		"imported": count,
	})
}

// --- Container handlers ---

type containerHandlers struct {
	service *services.ContainerService
	db      *state.DB
	lxd     *services.LXDService
	deploy  *services.DeployService
}

func (h *containerHandlers) listContainers(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "id")
	containers, err := h.service.ListContainers(projectID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if containers == nil {
		containers = []state.Container{}
	}
	respondOK(w, containers)
}

func (h *containerHandlers) startContainer(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "id")
	containerID := chi.URLParam(r, "containerId")

	container, err := h.db.GetContainer(containerID)
	if err != nil || container == nil {
		respondError(w, http.StatusNotFound, "container not found")
		return
	}

	if err := h.service.RestartContainer(r.Context(), projectID); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "started"})
}

func (h *containerHandlers) stopContainer(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "id")

	if err := h.service.StopContainer(r.Context(), projectID); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "stopped"})
}

func (h *containerHandlers) restartContainer(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "id")

	if err := h.service.RestartContainer(r.Context(), projectID); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "restarted"})
}

func (h *containerHandlers) removeContainer(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "id")

	if err := h.service.RemoveContainer(r.Context(), projectID); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "removed"})
}

func (h *containerHandlers) getContainerLogs(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")
	lines := 100
	if q := r.URL.Query().Get("lines"); q != "" {
		if n, err := strconv.Atoi(q); err == nil {
			lines = n
		}
	}

	logs, err := h.service.GetContainerLogs(r.Context(), containerID, lines)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]interface{}{
		"logs": logs,
	})
}

func (h *containerHandlers) updatePortMapping(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")

	container, err := h.db.GetContainer(containerID)
	if err != nil || container == nil {
		respondError(w, http.StatusNotFound, "container not found")
		return
	}

	var body struct {
		HostPort      int `json:"host_port"`
		ContainerPort int `json:"container_port"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Parse existing port mappings to get current values
	var mapping struct {
		Host      string `json:"host"`
		Container string `json:"container"`
	}
	if err := json.Unmarshal([]byte(container.PortMappings), &mapping); err != nil {
		respondError(w, http.StatusInternalServerError, "failed to parse existing port mappings")
		return
	}
	oldHostPort, _ := strconv.Atoi(mapping.Host)
	oldContainerPort, _ := strconv.Atoi(mapping.Container)

	// Use existing values if not provided
	newHostPort := oldHostPort
	newContainerPort := oldContainerPort
	if body.HostPort > 0 {
		newHostPort = body.HostPort
	}
	if body.ContainerPort > 0 {
		newContainerPort = body.ContainerPort
	}

	if newHostPort < 1 || newHostPort > 65535 {
		respondError(w, http.StatusBadRequest, "host_port must be between 1 and 65535")
		return
	}
	if newContainerPort < 1 || newContainerPort > 65535 {
		respondError(w, http.StatusBadRequest, "container_port must be between 1 and 65535")
		return
	}

	if oldHostPort == newHostPort && oldContainerPort == newContainerPort {
		respondOK(w, map[string]interface{}{
			"message":        "port mapping unchanged",
			"host_port":      newHostPort,
			"container_port": newContainerPort,
		})
		return
	}

	// Update the LXD proxy device
	if err := h.lxd.UpdatePortMapping(r.Context(), container.ContainerID, oldContainerPort, newContainerPort, newHostPort); err != nil {
		respondError(w, http.StatusInternalServerError, fmt.Sprintf("failed to update port mapping: %s", err.Error()))
		return
	}

	// Update the container record in the database
	container.PortMappings = fmt.Sprintf(`{"host":"%d","container":"%d"}`, newHostPort, newContainerPort)
	if err := h.db.UpdateContainer(container); err != nil {
		respondError(w, http.StatusInternalServerError, fmt.Sprintf("failed to update container record: %s", err.Error()))
		return
	}

	// If the container's project has a domain, re-sync Nginx config so it routes to the new host port
	if h.deploy != nil && container.ProjectID != "" {
		if proj, err := h.db.GetProject(container.ProjectID); err == nil && proj != nil && proj.Domain != "" {
			_, _ = h.deploy.ApplyNginxForDeploy(r.Context(), proj, proj.Domain, "", true, 0, newHostPort)
		}
	}

	respondOK(w, map[string]interface{}{
		"message":            "port mapping updated",
		"host_port":          newHostPort,
		"container_port":     newContainerPort,
		"old_host_port":      oldHostPort,
		"old_container_port": oldContainerPort,
	})
}

func (h *containerHandlers) stopContainerByID(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")

	container, err := h.db.GetContainer(containerID)
	if err != nil || container == nil {
		respondError(w, http.StatusNotFound, "container not found")
		return
	}

	if err := h.service.StopContainerByName(r.Context(), container.Name); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "stopped"})
}

func (h *containerHandlers) restartContainerByID(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")

	container, err := h.db.GetContainer(containerID)
	if err != nil || container == nil {
		respondError(w, http.StatusNotFound, "container not found")
		return
	}

	if err := h.service.RestartContainerByName(r.Context(), container.Name); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "restarted"})
}

// Application service handlers (inside container)

func (h *containerHandlers) getContainerStatus(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")

	container, err := h.db.GetContainer(containerID)
	if err != nil || container == nil {
		respondError(w, http.StatusNotFound, "container not found")
		return
	}

	// Get real container status from LXD
	lxdStatus, err := h.service.GetContainerStatus(r.Context(), container.ContainerID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Get application service status inside container
	serviceStatus := "unknown"
	if h.lxd != nil {
		svcStatus, svcErr := h.lxd.GetAppServiceStatus(r.Context(), container.ContainerID)
		if svcErr == nil {
			serviceStatus = svcStatus
		}
	}

	respondOK(w, map[string]interface{}{
		"containerID":     container.ContainerID,
		"containerName":   container.Name,
		"containerStatus": lxdStatus,
		"serviceStatus":   serviceStatus,
		"portMappings":    container.PortMappings,
		"status":          container.Status,
	})
}

func (h *containerHandlers) getAppServiceStatus(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")

	container, err := h.db.GetContainer(containerID)
	if err != nil || container == nil {
		respondError(w, http.StatusNotFound, "container not found")
		return
	}

	serviceStatus, err := h.lxd.GetAppServiceStatus(r.Context(), container.ContainerID)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{
		"status":      serviceStatus,
		"containerID": container.ContainerID,
	})
}

func (h *containerHandlers) startAppService(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")

	container, err := h.db.GetContainer(containerID)
	if err != nil || container == nil {
		respondError(w, http.StatusNotFound, "container not found")
		return
	}

	if err := h.lxd.StartAppService(r.Context(), container.ContainerID); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "started"})
}

func (h *containerHandlers) stopAppService(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")

	container, err := h.db.GetContainer(containerID)
	if err != nil || container == nil {
		respondError(w, http.StatusNotFound, "container not found")
		return
	}

	if err := h.lxd.StopAppService(r.Context(), container.ContainerID); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "stopped"})
}

func (h *containerHandlers) restartAppService(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")

	container, err := h.db.GetContainer(containerID)
	if err != nil || container == nil {
		respondError(w, http.StatusNotFound, "container not found")
		return
	}

	if err := h.lxd.RestartAppService(r.Context(), container.ContainerID); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{"status": "restarted"})
}

func (h *containerHandlers) getAppServiceLogs(w http.ResponseWriter, r *http.Request) {
	containerID := chi.URLParam(r, "containerId")
	lines := 100

	if q := r.URL.Query().Get("lines"); q != "" {
		if n, err := strconv.Atoi(q); err == nil {
			lines = n
		}
	}

	container, err := h.db.GetContainer(containerID)
	if err != nil || container == nil {
		respondError(w, http.StatusNotFound, "container not found")
		return
	}

	logs, err := h.lxd.GetAppServiceLogs(r.Context(), container.ContainerID, lines)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{
		"logs":        logs,
		"containerID": container.ContainerID,
	})
}

// --- Deploy Log handlers ---

type deployLogHandlers struct {
	db *state.DB
}

func (h *deployLogHandlers) getDeployLogs(w http.ResponseWriter, r *http.Request) {
	deployID := chi.URLParam(r, "deployId")
	limit := 1000
	offset := 0

	if q := r.URL.Query().Get("limit"); q != "" {
		if n, err := strconv.Atoi(q); err == nil {
			limit = n
		}
	}
	if q := r.URL.Query().Get("offset"); q != "" {
		if n, err := strconv.Atoi(q); err == nil {
			offset = n
		}
	}

	logs, err := h.db.ListDeployLogs(deployID, limit, offset)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if logs == nil {
		logs = []state.DeployLog{}
	}

	respondOK(w, logs)
}

// --- Cleanup handlers ---

type cleanupHandlers struct {
	service *services.CleanupService
}

func (h *cleanupHandlers) runCleanup(w http.ResponseWriter, r *http.Request) {
	report := h.service.RunFullCleanup(r.Context())
	respondOK(w, report)
}

func (h *cleanupHandlers) getCleanupStatus(w http.ResponseWriter, r *http.Request) {
	report := h.service.GetOrphanReport(r.Context())
	respondOK(w, report)
}

// --- AP (Access Point) handlers ---

type apHandlers struct {
	service *services.WifiAP
}

func (h *apHandlers) getStatus(w http.ResponseWriter, r *http.Request) {
	status, err := h.service.GetStatus(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, status)
}

func (h *apHandlers) getConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := h.service.GetConfig()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, cfg)
}

func (h *apHandlers) updateConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SSID     string `json:"ssid"`
		Password string `json:"password"`
		Channel  int    `json:"channel"`
	}
	if err := parseBody(r, &body); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if body.Password != "" && len(body.Password) < 8 {
		respondError(w, http.StatusBadRequest, "password must be at least 8 characters")
		return
	}

	if err := h.service.UpdateConfig(r.Context(), body.SSID, body.Password, body.Channel); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "updated"})
}

func (h *apHandlers) enable(w http.ResponseWriter, r *http.Request) {
	if err := h.service.EnableAP(r.Context()); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "enabled"})
}

func (h *apHandlers) disable(w http.ResponseWriter, r *http.Request) {
	if err := h.service.DisableAP(r.Context()); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondOK(w, map[string]string{"status": "disabled"})
}

// Image management handlers

func (h *containerHandlers) listImages(w http.ResponseWriter, r *http.Request) {
	if h.lxd == nil || h.lxd.ImageBuilder == nil {
		respondError(w, http.StatusServiceUnavailable, "LXD service not available")
		return
	}

	images, err := h.lxd.ImageBuilder.ListImages(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]interface{}{
		"images": images,
	})
}

func (h *containerHandlers) buildImage(w http.ResponseWriter, r *http.Request) {
	if h.lxd == nil || h.lxd.ImageBuilder == nil {
		respondError(w, http.StatusServiceUnavailable, "LXD service not available")
		return
	}

	imageTypeParam := chi.URLParam(r, "imageType")
	imageType := services.ImageType(imageTypeParam)

	if err := h.lxd.ImageBuilder.EnsureImage(r.Context(), imageType); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{
		"status": "built",
		"image":  string(imageType),
	})
}

func (h *containerHandlers) deleteImage(w http.ResponseWriter, r *http.Request) {
	if h.lxd == nil || h.lxd.ImageBuilder == nil {
		respondError(w, http.StatusServiceUnavailable, "LXD service not available")
		return
	}

	imageName := chi.URLParam(r, "imageName")

	if err := h.lxd.ImageBuilder.DeleteImage(r.Context(), imageName); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	respondOK(w, map[string]string{
		"status": "deleted",
		"image":  imageName,
	})
}
