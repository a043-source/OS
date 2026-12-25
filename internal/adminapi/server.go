// Package adminapi exposes the authenticated local-network administration API.
package adminapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/network"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/system"
	"oldpc2cloud/internal/users"
)

const (
	APIVersion       = 1
	Port             = 8790
	tokenIdleTimeout = 30 * time.Minute
	maxRequestBytes  = 64 * 1024
)

type session struct {
	username   string
	lastActive time.Time
}

type loginWindow struct {
	started  time.Time
	failures int
}

// Server serves the HTTP API and UDP discovery protocol.
type Server struct {
	paths   paths.Paths
	version string
	system  *system.Manager
	network *network.Service
	logger  *slog.Logger

	mu             sync.Mutex
	configMu       sync.Mutex
	sessions       map[[32]byte]session
	loginAttempts  map[string]loginWindow
	onConfigChange func(*config.Config)

	httpServer   *http.Server
	httpListener net.Listener
	udpConn      *net.UDPConn
}

// New creates an API server for the given OldPC2Cloud instance.
func New(p paths.Paths, version string, systemManager *system.Manager, networkService *network.Service, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		paths: p, version: version, system: systemManager, network: networkService, logger: logger,
		sessions: make(map[[32]byte]session), loginAttempts: make(map[string]loginWindow),
	}
}

// SetOnConfigChange registers a callback used to refresh the running console.
func (s *Server) SetOnConfigChange(callback func(*config.Config)) {
	s.mu.Lock()
	s.onConfigChange = callback
	s.mu.Unlock()
}

// Handler returns the API routes for tests and embedding.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/info", s.handleInfo)
	mux.HandleFunc("POST /api/v1/login", s.handleLogin)
	mux.HandleFunc("GET /api/v1/settings", s.requireAdmin(s.handleGetSettings))
	mux.HandleFunc("PATCH /api/v1/settings", s.requireAdmin(s.handlePatchSettings))
	mux.HandleFunc("POST /api/v1/restart", s.requireAdmin(s.handleRestart))
	routes := map[string]map[string]bool{
		"/api/v1/info":     {http.MethodGet: true},
		"/api/v1/login":    {http.MethodPost: true},
		"/api/v1/settings": {http.MethodGet: true, http.MethodPatch: true},
		"/api/v1/restart":  {http.MethodPost: true},
	}
	return securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods, knownPath := routes[r.URL.Path]
		if !knownPath {
			writeError(w, http.StatusNotFound, "not_found", "API-Endpunkt wurde nicht gefunden.")
			return
		}
		if !methods[r.Method] {
			w.Header().Set("Allow", strings.Join(allowedMethods(methods), ", "))
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "HTTP-Methode ist für diesen API-Endpunkt nicht erlaubt.")
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

func allowedMethods(methods map[string]bool) []string {
	out := make([]string, 0, len(methods))
	for method := range methods {
		out = append(out, method)
	}
	sort.Strings(out)
	return out
}

// Start listens for HTTP requests and discovery packets on TCP/UDP port 8790.
func (s *Server) Start() error {
	listener, err := net.Listen("tcp", net.JoinHostPort("", strconv.Itoa(Port)))
	if err != nil {
		return fmt.Errorf("listen for admin API: %w", err)
	}
	udpConn, err := net.ListenUDP("udp", &net.UDPAddr{Port: Port})
	if err != nil {
		_ = listener.Close()
		return fmt.Errorf("listen for server discovery: %w", err)
	}
	s.httpListener = listener
	s.udpConn = udpConn
	s.httpServer = &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      150 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 * 1024,
	}
	go s.serveHTTP()
	go s.serveDiscovery()
	return nil
}

func (s *Server) serveHTTP() {
	if err := s.httpServer.Serve(s.httpListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		s.logger.Error("admin API stopped", "error", err)
	}
}

// Close gracefully stops both listeners.
func (s *Server) Close(ctx context.Context) error {
	var errs []error
	if s.httpServer != nil {
		if err := s.httpServer.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if s.udpConn != nil {
		if err := s.udpConn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

type apiError struct {
	Code    string `json:"error"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, apiError{Code: code, Message: message})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.Load(s.paths.ConfigFile())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "settings_unavailable", "Serverinformationen sind derzeit nicht verfügbar.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": cfg.System.Name, "hostname": cfg.System.Hostname, "version": s.version,
		"api_version": APIVersion, "port": Port,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	remote := remoteHost(r.RemoteAddr)
	if !s.beginLoginAttempt(remote) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "Zu viele fehlgeschlagene Anmeldungen. Bitte warte fünf Minuten.")
		return
	}
	var credentials struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &credentials); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Anmeldedaten sind ungültig.")
		return
	}
	if credentials.Username == "" || credentials.Password == "" || len(credentials.Password) > 1024 {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Benutzername oder Passwort ist ungültig.")
		return
	}
	file, err := users.Load(s.paths.UsersFile())
	if err != nil {
		s.logger.Error("admin login could not read user list", "error", err)
		writeError(w, http.StatusServiceUnavailable, "auth_unavailable", "Anmeldung ist derzeit nicht verfügbar.")
		return
	}
	user, ok := file.Find(credentials.Username)
	if !ok || !user.IsAdmin() || !users.CheckPassword(user, credentials.Password) {
		writeError(w, http.StatusUnauthorized, "unauthorized", "Benutzername oder Passwort ist ungültig.")
		return
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		s.logger.Error("admin token generation failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Anmeldetoken konnte nicht erstellt werden.")
		return
	}
	token := hex.EncodeToString(tokenBytes)
	digest := sha256.Sum256([]byte(token))
	now := time.Now()
	s.mu.Lock()
	for existing, current := range s.sessions {
		if now.Sub(current.lastActive) >= tokenIdleTimeout {
			delete(s.sessions, existing)
		}
	}
	s.sessions[digest] = session{username: user.Username, lastActive: now}
	delete(s.loginAttempts, remote)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"token": token, "expires_at": now.Add(tokenIdleTimeout).UTC().Format(time.RFC3339),
	})
}

func (s *Server) beginLoginAttempt(remote string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	window, ok := s.loginAttempts[remote]
	if !ok || now.Sub(window.started) >= 5*time.Minute {
		window = loginWindow{started: now}
	}
	if window.failures >= 10 {
		return false
	}
	window.failures++
	s.loginAttempts[remote] = window
	if len(s.loginAttempts) > 1024 {
		for host, entry := range s.loginAttempts {
			if now.Sub(entry.started) >= 5*time.Minute {
				delete(s.loginAttempts, host)
			}
		}
	}
	return true
}

type contextKey uint8

const usernameContextKey contextKey = iota

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		header := strings.TrimSpace(r.Header.Get("Authorization"))
		token, ok := strings.CutPrefix(header, "Bearer ")
		if !ok || token == "" || len(token) != 64 {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Anmeldung erforderlich oder Sitzung abgelaufen.")
			return
		}
		digest := sha256.Sum256([]byte(token))
		now := time.Now()
		s.mu.Lock()
		current, found := s.sessions[digest]
		if found && now.Sub(current.lastActive) < tokenIdleTimeout {
			current.lastActive = now
			s.sessions[digest] = current
		} else if found {
			delete(s.sessions, digest)
			found = false
		}
		s.mu.Unlock()
		if !found {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Anmeldung erforderlich oder Sitzung abgelaufen.")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), usernameContextKey, current.username)))
	}
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.Load(s.paths.ConfigFile())
	if err != nil {
		s.logger.Error("admin API could not load settings", "error", err)
		writeError(w, http.StatusServiceUnavailable, "settings_unavailable", "Einstellungen konnten nicht geladen werden.")
		return
	}
	appliedAt, err := s.appliedAt()
	if err != nil {
		s.logger.Error("admin API could not read settings timestamp", "error", err)
		writeError(w, http.StatusInternalServerError, "settings_unavailable", "Zeitpunkt der Einstellungen konnte nicht gelesen werden.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": cfg, "applied_at": appliedAt,
	})
}

func (s *Server) handlePatchSettings(w http.ResponseWriter, r *http.Request) {
	patch, err := decodeObject(w, r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Änderungen müssen ein gültiges JSON-Objekt sein.")
		return
	}
	if len(patch) == 0 {
		writeError(w, http.StatusBadRequest, "empty_patch", "Es wurden keine Änderungen übermittelt.")
		return
	}

	s.configMu.Lock()
	defer s.configMu.Unlock()
	oldCfg, err := config.Load(s.paths.ConfigFile())
	if err != nil {
		s.logger.Error("admin API could not load settings before update", "error", err)
		writeError(w, http.StatusServiceUnavailable, "settings_unavailable", "Einstellungen konnten nicht geladen werden.")
		return
	}
	oldJSON, err := json.Marshal(oldCfg)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Einstellungen konnten nicht verarbeitet werden.")
		return
	}
	var current map[string]json.RawMessage
	if err := json.Unmarshal(oldJSON, &current); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Einstellungen konnten nicht verarbeitet werden.")
		return
	}
	if err := mergePatch(current, patch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Änderungen enthalten ungültige verschachtelte Werte.")
		return
	}
	mergedJSON, err := json.Marshal(current)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Einstellungen konnten nicht verarbeitet werden.")
		return
	}
	newCfg := config.Default()
	decoder := json.NewDecoder(strings.NewReader(string(mergedJSON)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(newCfg); err != nil {
		writeError(w, http.StatusBadRequest, "unknown_setting", "Die Anfrage enthält ein unbekanntes oder ungültiges Einstellungsfeld.")
		return
	}
	if validationErr := config.Validate(newCfg); validationErr != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error": "validation_failed", "message": "Einstellungen sind ungültig. Bitte prüfe die angegebenen Felder.",
			"fields": validationFields(validationErr),
		})
		return
	}
	if !newCfg.Network.WifiEnabled && !newCfg.Network.EthernetEnabled {
		writeError(w, http.StatusUnprocessableEntity, "validation_failed", "Mindestens WLAN oder LAN muss aktiviert bleiben, damit der Server erreichbar bleibt.")
		return
	}
	if s.network != nil && !reflect.DeepEqual(oldCfg.Network, newCfg.Network) {
		reachabilityCtx, reachabilityCancel := context.WithTimeout(r.Context(), 5*time.Second)
		interfaces, inspectErr := s.network.Interfaces(reachabilityCtx)
		reachabilityCancel()
		if inspectErr != nil || !hasEnabledConnection(interfaces, newCfg.Network) {
			writeError(w, http.StatusUnprocessableEntity, "network_lockout", "Die Änderung könnte die Netzwerkverbindung unterbrechen. Mindestens eine aktuell verbundene, aktivierte Netzwerkschnittstelle muss erhalten bleiben.")
			return
		}
	}
	if err := config.Save(s.paths.ConfigFile(), newCfg); err != nil {
		s.logger.Error("admin API could not save settings", "error", err)
		writeError(w, http.StatusInternalServerError, "save_failed", "Einstellungen konnten nicht sicher gespeichert werden.")
		return
	}
	savedCfg, err := config.Load(s.paths.ConfigFile())
	if err != nil {
		s.logger.Error("admin API could not reload saved settings", "error", err)
		writeError(w, http.StatusInternalServerError, "reload_failed", "Einstellungen wurden gespeichert, konnten aber nicht erneut geladen werden.")
		return
	}
	appliedAt, err := s.appliedAt()
	if err != nil {
		s.logger.Error("admin API could not read saved settings timestamp", "error", err)
		writeError(w, http.StatusInternalServerError, "settings_unavailable", "Einstellungen wurden gespeichert, aber ihr Zeitpunkt konnte nicht gelesen werden.")
		return
	}

	var applyErrs []error
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	if s.system != nil {
		applyErrs = append(applyErrs, s.system.ApplyChanges(ctx, oldCfg, savedCfg)...)
	}
	cancel()
	if len(applyErrs) > 0 {
		for _, applyErr := range applyErrs {
			s.logger.Warn("admin setting saved but could not be applied", "error", applyErr)
		}
	}
	s.mu.Lock()
	callback := s.onConfigChange
	s.mu.Unlock()
	if callback != nil {
		callback(savedCfg.Clone())
	}
	restartRequired := requiresRestart(oldCfg, savedCfg)
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": savedCfg, "applied_at": appliedAt,
		"restart_required": restartRequired, "apply_errors": userFacingApplyErrors(applyErrs),
	})
}

func (s *Server) appliedAt() (string, error) {
	info, err := os.Stat(s.paths.ConfigFile())
	if err != nil {
		return "", err
	}
	return info.ModTime().UTC().Format(time.RFC3339), nil
}

func mergePatch(target map[string]json.RawMessage, patch map[string]json.RawMessage) error {
	for key, patchJSON := range patch {
		if strings.TrimSpace(string(patchJSON)) == "null" {
			return fmt.Errorf("null settings are not supported")
		}
		trimmed := strings.TrimSpace(string(patchJSON))
		if strings.HasPrefix(trimmed, "{") {
			var patchValue map[string]json.RawMessage
			if err := json.Unmarshal(patchJSON, &patchValue); err != nil {
				return err
			}
			var targetValue map[string]json.RawMessage
			if existing := target[key]; len(existing) > 0 {
				if err := json.Unmarshal(existing, &targetValue); err != nil {
					return err
				}
			}
			if targetValue == nil {
				targetValue = make(map[string]json.RawMessage)
			}
			if err := mergePatch(targetValue, patchValue); err != nil {
				return err
			}
			encoded, err := json.Marshal(targetValue)
			if err != nil {
				return err
			}
			target[key] = encoded
			continue
		}
		target[key] = append(json.RawMessage(nil), patchJSON...)
	}
	return nil
}

func validationFields(err error) []map[string]string {
	var validationErr *config.ValidationError
	if !errors.As(err, &validationErr) {
		return []map[string]string{{"field": "settings", "message": "Ungültiger Einstellungswert."}}
	}
	fields := make([]map[string]string, 0, len(validationErr.Fields))
	for _, field := range validationErr.Fields {
		fields = append(fields, map[string]string{"field": field.Field, "message": "Ungültiger Einstellungswert."})
	}
	return fields
}

func requiresRestart(old, current *config.Config) bool {
	return old.System.Hostname != current.System.Hostname ||
		old.Boot != current.Boot ||
		old.Sound != current.Sound ||
		!reflect.DeepEqual(old.Network, current.Network) ||
		old.Security != current.Security
}

func hasEnabledConnection(interfaces []network.Interface, cfg config.NetworkConfig) bool {
	for _, iface := range interfaces {
		if !iface.Connected() {
			continue
		}
		if iface.Type == "wifi" && cfg.WifiEnabled || iface.Type == "ethernet" && cfg.EthernetEnabled {
			return true
		}
	}
	return false
}

func userFacingApplyErrors(errs []error) []string {
	out := make([]string, 0, len(errs))
	for _, err := range errs {
		message := "Eine Systemänderung konnte nicht angewendet werden."
		text := strings.ToLower(err.Error())
		switch {
		case strings.Contains(text, "hostname"):
			message = "Der Hostname konnte nicht angewendet werden."
		case strings.Contains(text, "timezone"):
			message = "Die Zeitzone konnte nicht angewendet werden."
		case strings.Contains(text, "keyboard"):
			message = "Das Tastaturlayout konnte nicht angewendet werden."
		case strings.Contains(text, "ssh"):
			message = "Die SSH-Einstellungen wurden vom System abgelehnt."
		case strings.Contains(text, "networkmanager"), strings.Contains(text, "nmcli"), strings.Contains(text, "ethernet"), strings.Contains(text, "wifi"):
			message = "Die Netzwerkeinstellungen konnten nicht angewendet werden."
		}
		out = append(out, message)
	}
	return out
}

func (s *Server) handleRestart(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Confirmed bool `json:"confirmed"`
	}
	if err := decodeJSON(w, r, &request); err != nil || !request.Confirmed {
		writeError(w, http.StatusBadRequest, "confirmation_required", "Der Serverneustart muss ausdrücklich bestätigt werden.")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true})
	if s.system == nil {
		s.logger.Error("admin API restart requested but system manager is unavailable")
		return
	}
	go func() {
		time.Sleep(500 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := s.system.Reboot(ctx); err != nil {
			s.logger.Error("admin API server restart failed", "error", err)
		}
	}()
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dest any) error {
	if r.Body == nil {
		return errors.New("request body is empty")
	}
	defer r.Body.Close()
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dest); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return errors.New("request body contains trailing data")
	}
	return nil
}

func decodeObject(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := decodeJSON(w, r, &object); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, errors.New("request must be an object")
	}
	return object, nil
}

func remoteHost(remote string) string {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return remote
	}
	return host
}

func (s *Server) serveDiscovery() {
	buffer := make([]byte, 512)
	for {
		n, remote, err := s.udpConn.ReadFromUDP(buffer)
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				s.logger.Error("UDP discovery listener failed", "error", err)
			}
			return
		}
		if strings.TrimSpace(string(buffer[:n])) != "OLDPC2CLOUD_DISCOVER_V1" {
			continue
		}
		cfg, err := config.Load(s.paths.ConfigFile())
		if err != nil {
			s.logger.Warn("could not load settings for UDP discovery", "error", err)
			continue
		}
		reply, err := json.Marshal(map[string]any{
			"name": cfg.System.Name, "hostname": cfg.System.Hostname,
			"port": Port, "version": s.version, "api_version": APIVersion,
		})
		if err != nil {
			continue
		}
		if _, err := s.udpConn.WriteToUDP(reply, remote); err != nil && !errors.Is(err, net.ErrClosed) {
			s.logger.Warn("could not send UDP discovery response", "error", err)
		}
	}
}
