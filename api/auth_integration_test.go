package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// setupAuthIntegrationTest creates a temporary home with credentials and returns
// a cleanup function. It also initializes the token secret.
func setupAuthIntegrationTest(t *testing.T) func() {
	t.Helper()

	tmpHome := t.TempDir()
	userDir := filepath.Join(tmpHome, ".opencloud", "user")
	if err := os.MkdirAll(userDir, 0755); err != nil {
		t.Fatalf("failed to create test user dir: %v", err)
	}

	hash, err := bcrypt.GenerateFromPassword([]byte("testpass"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("failed to hash test password: %v", err)
	}

	content := "testuser:" + string(hash) + "\n"
	credFile := filepath.Join(userDir, "credentials")
	if err := os.WriteFile(credFile, []byte(content), 0600); err != nil {
		t.Fatalf("failed to write credentials file: %v", err)
	}

	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpHome)

	return func() {
		os.Setenv("HOME", origHome)
		sessionStore.Lock()
		sessionStore.data = make(map[string]*userSession)
		sessionStore.Unlock()
	}
}

// getValidAccessToken logs in and returns a valid access token for use in tests.
func getValidAccessToken(t *testing.T) string {
	t.Helper()

	body, _ := json.Marshal(loginRequest{Username: "testuser", Password: "testpass"})
	loginReq := httptest.NewRequest(http.MethodPost, "/user/login", bytes.NewBuffer(body))
	loginReq.Header.Set("Content-Type", "application/json")
	loginW := httptest.NewRecorder()
	Login(loginW, loginReq)

	if loginW.Code != http.StatusOK {
		t.Fatalf("login failed: %d — %s", loginW.Code, loginW.Body.String())
	}

	var loginResp loginResponse
	if err := json.NewDecoder(loginW.Body).Decode(&loginResp); err != nil {
		t.Fatalf("failed to decode login response: %v", err)
	}

	return loginResp.AccessToken
}

// getValidCLIToken creates and returns a valid CLI token.
func getValidCLIToken(t *testing.T) string {
	t.Helper()

	genReq := httptest.NewRequest(http.MethodPost, "/generate-cli-token", nil)
	genW := httptest.NewRecorder()
	GenerateCLITokenHandler(genW, genReq)

	if genW.Code != http.StatusOK {
		t.Fatalf("failed to generate CLI token: %d", genW.Code)
	}

	var resp GenerateCLITokenResponse
	if err := json.NewDecoder(genW.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode CLI token response: %v", err)
	}

	return resp.Token
}

// TestWithSessionOrCLIAuthValidAccessToken verifies that a request with a
// valid JWT access token is allowed through.
func TestWithSessionOrCLIAuthValidAccessToken(t *testing.T) {
	cleanup := setupAuthIntegrationTest(t)
	defer cleanup()

	accessToken := getValidAccessToken(t)

	called := false
	inner := func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}
	handler := WithSessionOrCLIAuth(inner)

	req := httptest.NewRequest(http.MethodGet, "/some-endpoint", nil)
	req.Header.Set("AccessToken", accessToken)
	w := httptest.NewRecorder()
	handler(w, req)

	if !called {
		t.Error("inner handler should have been called with valid access token")
	}
	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
}

// TestWithSessionOrCLIAuthValidCLIToken verifies that a request with a
// valid CLI token in Basic auth is allowed through.
func TestWithSessionOrCLIAuthValidCLIToken(t *testing.T) {
	cleanup := setupAuthIntegrationTest(t)
	defer cleanup()

	cliToken := getValidCLIToken(t)

	called := false
	inner := func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}
	handler := WithSessionOrCLIAuth(inner)

	req := httptest.NewRequest(http.MethodGet, "/some-endpoint", nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(cliToken+":")))
	w := httptest.NewRecorder()
	handler(w, req)

	if !called {
		t.Error("inner handler should have been called with valid CLI token")
	}
	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
}

// TestWithSessionOrCLIAuthNoCredentials verifies that a request without
// any credentials is rejected with 401.
func TestWithSessionOrCLIAuthNoCredentials(t *testing.T) {
	cleanup := setupAuthIntegrationTest(t)
	defer cleanup()

	called := false
	inner := func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}
	handler := WithSessionOrCLIAuth(inner)

	req := httptest.NewRequest(http.MethodGet, "/some-endpoint", nil)
	w := httptest.NewRecorder()
	handler(w, req)

	if called {
		t.Error("inner handler should not have been called without credentials")
	}
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

// TestWithSessionOrCLIAuthExpiredAccessToken verifies that an expired
// access token is rejected with 401.
func TestWithSessionOrCLIAuthExpiredAccessToken(t *testing.T) {
	cleanup := setupAuthIntegrationTest(t)
	defer cleanup()

	// Create an expired token
	jti, _ := generateTokenID()
	expiredToken, _ := makeToken(tokenClaims{
		Subject:   "testuser",
		IssuedAt:  time.Now().Add(-2 * time.Hour).Unix(),
		ExpiresAt: time.Now().Add(-1 * time.Hour).Unix(), // Expired
		TokenID:   jti,
		TokenType: "access",
	})

	called := false
	inner := func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}
	handler := WithSessionOrCLIAuth(inner)

	req := httptest.NewRequest(http.MethodGet, "/some-endpoint", nil)
	req.Header.Set("AccessToken", expiredToken)
	w := httptest.NewRecorder()
	handler(w, req)

	if called {
		t.Error("inner handler should not have been called with expired token")
	}
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

// TestWithSessionOrCLIAuthInvalidAccessToken verifies that a malformed
// or tampered access token is rejected with 401.
func TestWithSessionOrCLIAuthInvalidAccessToken(t *testing.T) {
	cleanup := setupAuthIntegrationTest(t)
	defer cleanup()

	called := false
	inner := func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}
	handler := WithSessionOrCLIAuth(inner)

	req := httptest.NewRequest(http.MethodGet, "/some-endpoint", nil)
	req.Header.Set("AccessToken", "invalid.token.format")
	w := httptest.NewRecorder()
	handler(w, req)

	if called {
		t.Error("inner handler should not have been called with invalid token")
	}
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

// TestWithSessionOrCLIAuthRefreshTokenRejected verifies that a refresh token
// (not an access token) is rejected even if valid.
func TestWithSessionOrCLIAuthRefreshTokenRejected(t *testing.T) {
	cleanup := setupAuthIntegrationTest(t)
	defer cleanup()

	// Get a valid access token so we have a session, then extract the refresh token
	body, _ := json.Marshal(loginRequest{Username: "testuser", Password: "testpass"})
	loginReq := httptest.NewRequest(http.MethodPost, "/user/login", bytes.NewBuffer(body))
	loginReq.Header.Set("Content-Type", "application/json")
	loginW := httptest.NewRecorder()
	Login(loginW, loginReq)

	var loginResp loginResponse
	json.NewDecoder(loginW.Body).Decode(&loginResp)

	// Try to use the refresh token as an access token
	called := false
	inner := func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}
	handler := WithSessionOrCLIAuth(inner)

	req := httptest.NewRequest(http.MethodGet, "/some-endpoint", nil)
	req.Header.Set("AccessToken", loginResp.RefreshToken) // Use refresh token instead
	w := httptest.NewRecorder()
	handler(w, req)

	if called {
		t.Error("inner handler should not have been called with refresh token")
	}
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

// TestWithSessionOrCLIAuthInvalidCLIToken verifies that an invalid CLI token
// is rejected with 401.
func TestWithSessionOrCLIAuthInvalidCLIToken(t *testing.T) {
	cleanup := setupAuthIntegrationTest(t)
	defer cleanup()

	called := false
	inner := func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}
	handler := WithSessionOrCLIAuth(inner)

	req := httptest.NewRequest(http.MethodGet, "/some-endpoint", nil)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("invalidtoken:")))
	w := httptest.NewRecorder()
	handler(w, req)

	if called {
		t.Error("inner handler should not have been called with invalid CLI token")
	}
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

// TestWithSessionOrCLIAuthBearerSchemeRejected verifies that ****** (non-Basic auth) are rejected.
func TestWithSessionOrCLIAuthBearerSchemeRejected(t *testing.T) {
	cleanup := setupAuthIntegrationTest(t)
	defer cleanup()

	called := false
	inner := func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}
	handler := WithSessionOrCLIAuth(inner)

	req := httptest.NewRequest(http.MethodGet, "/some-endpoint", nil)
	req.Header.Set("Authorization", "******")
	w := httptest.NewRecorder()
	handler(w, req)

	if called {
		t.Error("inner handler should not have been called with ******")
	}
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

// TestLoginAndRefreshRequireNoToken verifies that login and refresh endpoints
// do not require a valid access token (they are public endpoints).
func TestLoginAndRefreshRequireNoToken(t *testing.T) {
	cleanup := setupAuthIntegrationTest(t)
	defer cleanup()

	// Test login endpoint without token
	loginBody, _ := json.Marshal(loginRequest{Username: "testuser", Password: "testpass"})
	loginReq := httptest.NewRequest(http.MethodPost, "/user/login", bytes.NewBuffer(loginBody))
	loginReq.Header.Set("Content-Type", "application/json")
	loginW := httptest.NewRecorder()
	Login(loginW, loginReq)

	if loginW.Code != http.StatusOK {
		t.Errorf("login should work without token, got %d", loginW.Code)
	}

	var loginResp loginResponse
	json.NewDecoder(loginW.Body).Decode(&loginResp)

	// Test refresh endpoint with valid token
	refreshReq := httptest.NewRequest(http.MethodGet, "/user/get-auth/", nil)
	refreshReq.Header.Set("AccessToken", loginResp.AccessToken)
	refreshW := httptest.NewRecorder()
	RefreshAuth(refreshW, refreshReq)

	if refreshW.Code != http.StatusOK {
		t.Errorf("refresh should work with valid token, got %d", refreshW.Code)
	}

	// Test refresh endpoint without token (should fail)
	refreshReq2 := httptest.NewRequest(http.MethodGet, "/user/get-auth/", nil)
	refreshW2 := httptest.NewRecorder()
	RefreshAuth(refreshW2, refreshReq2)

	if refreshW2.Code != http.StatusUnauthorized {
		t.Errorf("refresh should fail without token, got %d", refreshW2.Code)
	}
}
