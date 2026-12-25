package adminapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/paths"
	"oldpc2cloud/internal/users"
)

func testServer(t *testing.T, withAdmin bool) (*Server, paths.Paths) {
	t.Helper()
	p := paths.New(t.TempDir())
	if err := config.Save(p.ConfigFile(), config.Default()); err != nil {
		t.Fatal(err)
	}
	if withAdmin {
		hash, err := users.HashPassword("correct-horse-42")
		if err != nil {
			t.Fatal(err)
		}
		file := &users.File{
			Version: users.CurrentVersion, AdminUsername: "admin",
			Users: []users.User{{Username: "admin", Role: users.RoleAdmin, PasswordHash: hash, Modules: []string{users.AllModules}}},
		}
		if err := users.Save(p.UsersFile(), file); err != nil {
			t.Fatal(err)
		}
	}
	return New(p, "test-version", nil, nil, nil), p
}

func request(t *testing.T, handler http.Handler, method, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	return res
}

func getToken(t *testing.T, handler http.Handler) string {
	t.Helper()
	res := request(t, handler, http.MethodPost, "/api/v1/login", `{"username":"admin","password":"correct-horse-42"}`, "")
	if res.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", res.Code, res.Body.String())
	}
	var response struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response.Token
}

func TestInfoIsPublicAndSettingsRequireAdmin(t *testing.T) {
	server, _ := testServer(t, false)
	handler := server.Handler()

	info := request(t, handler, http.MethodGet, "/api/v1/info", "", "")
	if info.Code != http.StatusOK || !strings.Contains(info.Body.String(), `"api_version":1`) {
		t.Fatalf("info response = %d %s", info.Code, info.Body.String())
	}
	settings := request(t, handler, http.MethodGet, "/api/v1/settings", "", "")
	if settings.Code != http.StatusUnauthorized || !strings.Contains(settings.Body.String(), "Anmeldung erforderlich") {
		t.Fatalf("settings response = %d %s", settings.Code, settings.Body.String())
	}
	notFound := request(t, handler, http.MethodGet, "/api/v1/missing", "", "")
	if notFound.Code != http.StatusNotFound || !strings.Contains(notFound.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("not found response = %d %s", notFound.Code, notFound.Body.String())
	}
}

func TestLoginPatchAndSettingsReload(t *testing.T) {
	server, p := testServer(t, true)
	handler := server.Handler()
	token := getToken(t, handler)
	res := request(t, handler, http.MethodPatch, "/api/v1/settings", `{"interface":{"theme":"light"}}`, token)
	if res.Code != http.StatusOK {
		t.Fatalf("patch status = %d, body = %s", res.Code, res.Body.String())
	}
	var response struct {
		Settings config.Config `json:"settings"`
		Applied  string        `json:"applied_at"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Settings.Interface.Theme != "light" || response.Applied == "" {
		t.Fatalf("patch response = %+v", response)
	}
	reloaded, err := config.Load(filepath.Join(p.Root, "etc", "oldpc2cloud", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Interface.Theme != "light" {
		t.Fatalf("saved theme = %q, want light", reloaded.Interface.Theme)
	}
	get := request(t, handler, http.MethodGet, "/api/v1/settings", "", token)
	if get.Code != http.StatusOK || !bytes.Contains(get.Body.Bytes(), []byte(`"theme":"light"`)) {
		t.Fatalf("get response = %d %s", get.Code, get.Body.String())
	}
	if bytes.Contains(res.Body.Bytes(), []byte("password_hash")) || bytes.Contains(get.Body.Bytes(), []byte("password_hash")) {
		t.Fatal("API exposed an administrator password hash")
	}
}

func TestInvalidPatchDoesNotChangeSettings(t *testing.T) {
	server, p := testServer(t, true)
	handler := server.Handler()
	token := getToken(t, handler)
	res := request(t, handler, http.MethodPatch, "/api/v1/settings", `{"security":{"ssh_port":65536}}`, token)
	if res.Code != http.StatusUnprocessableEntity || !strings.Contains(res.Body.String(), "ungültig") {
		t.Fatalf("invalid patch response = %d %s", res.Code, res.Body.String())
	}
	reloaded, err := config.Load(filepath.Join(p.Root, "etc", "oldpc2cloud", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Security.SSHPort != 22 {
		t.Fatalf("invalid patch changed SSH port to %d", reloaded.Security.SSHPort)
	}
}

func TestPatchRejectsUnknownFieldsAndNetworkLockout(t *testing.T) {
	server, _ := testServer(t, true)
	handler := server.Handler()
	token := getToken(t, handler)

	unknown := request(t, handler, http.MethodPatch, "/api/v1/settings", `{"security":{"password":"secret"}}`, token)
	if unknown.Code != http.StatusBadRequest {
		t.Fatalf("unknown field response = %d %s", unknown.Code, unknown.Body.String())
	}
	lockout := request(t, handler, http.MethodPatch, "/api/v1/settings", `{"network":{"wifi_enabled":false,"ethernet_enabled":false}}`, token)
	if lockout.Code != http.StatusUnprocessableEntity || !strings.Contains(lockout.Body.String(), "Mindestens WLAN oder LAN") {
		t.Fatalf("network lockout response = %d %s", lockout.Code, lockout.Body.String())
	}
}

func TestRestartRequiresExplicitConfirmation(t *testing.T) {
	server, _ := testServer(t, true)
	handler := server.Handler()
	token := getToken(t, handler)
	res := request(t, handler, http.MethodPost, "/api/v1/restart", `{"confirmed":false}`, token)
	if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "ausdrücklich bestätigt") {
		t.Fatalf("restart response = %d %s", res.Code, res.Body.String())
	}
}

func TestTokenExpiresAfterThirtyMinutesOfInactivity(t *testing.T) {
	server, _ := testServer(t, true)
	handler := server.Handler()
	token := getToken(t, handler)
	digest := sha256.Sum256([]byte(token))
	server.mu.Lock()
	current := server.sessions[digest]
	current.lastActive = current.lastActive.Add(-tokenIdleTimeout)
	server.sessions[digest] = current
	server.mu.Unlock()

	res := request(t, handler, http.MethodGet, "/api/v1/settings", "", token)
	if res.Code != http.StatusUnauthorized || !strings.Contains(res.Body.String(), "Sitzung abgelaufen") {
		t.Fatalf("expired token response = %d %s", res.Code, res.Body.String())
	}
}
