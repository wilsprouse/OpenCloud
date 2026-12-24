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

	"golang.org/x/crypto/bcrypt"
)

// TestEndToEndAuthenticationFlow verifies the complete authentication flow:
// 1. Login with credentials to get JWT access token
// 2. Access protected route with JWT token (should succeed)
// 3. Access protected route without token (should fail)
// 4. Generate CLI token
// 5. Access protected route with CLI token (should succeed)
func TestEndToEndAuthenticationFlow(t *testing.T) {
	// Setup
	tmpHome := t.TempDir()
	userDir := filepath.Join(tmpHome, ".opencloud", "user")
	os.MkdirAll(userDir, 0755)

	hash, _ := bcrypt.GenerateFromPassword([]byte("testpass"), bcrypt.MinCost)
	content := "testuser:" + string(hash) + "\n"
	os.WriteFile(filepath.Join(userDir, "credentials"), []byte(content), 0600)

	origHome := os.Getenv("HOME")
	os.Setenv("HOME", tmpHome)
	defer func() {
		os.Setenv("HOME", origHome)
		sessionStore.Lock()
		sessionStore.data = make(map[string]*userSession)
		sessionStore.Unlock()
	}()

	// Step 1: Login and get access token
	loginBody, _ := json.Marshal(loginRequest{Username: "testuser", Password: "testpass"})
	loginReq := httptest.NewRequest(http.MethodPost, "/user/login", bytes.NewBuffer(loginBody))
	loginReq.Header.Set("Content-Type", "application/json")
	loginW := httptest.NewRecorder()
	Login(loginW, loginReq)

	if loginW.Code != http.StatusOK {
		t.Fatalf("Step 1 FAILED: Login returned %d (expected 200)", loginW.Code)
	}

	var resp loginResponse
	json.NewDecoder(loginW.Body).Decode(&resp)
	accessToken := resp.AccessToken
	t.Logf("✓ Step 1: Obtained access token")

	// Step 2: Try accessing protected route WITHOUT token (should fail with 401)
	mockHandler := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}
	protectedHandler := WithSessionOrCLIAuth(mockHandler)

	unauthedReq := httptest.NewRequest(http.MethodGet, "/protected", nil)
	unauthedW := httptest.NewRecorder()
	protectedHandler(unauthedW, unauthedReq)

	if unauthedW.Code != http.StatusUnauthorized {
		t.Fatalf("Step 2 FAILED: Unauthenticated access returned %d (expected 401)", unauthedW.Code)
	}
	t.Logf("✓ Step 2: Unauthenticated access correctly rejected with 401")

	// Step 3: Access WITH valid JWT token (should succeed with 200)
	authedReq := httptest.NewRequest(http.MethodGet, "/protected", nil)
	authedReq.Header.Set("AccessToken", accessToken)
	authedW := httptest.NewRecorder()
	protectedHandler(authedW, authedReq)

	if authedW.Code != http.StatusOK {
		t.Fatalf("Step 3 FAILED: JWT token access returned %d (expected 200)", authedW.Code)
	}
	t.Logf("✓ Step 3: Authenticated access with JWT token allowed (200)")

	// Step 4: Generate CLI token
	genReq := httptest.NewRequest(http.MethodPost, "/generate-cli-token", nil)
	genW := httptest.NewRecorder()
	GenerateCLITokenHandler(genW, genReq)

	var genResp GenerateCLITokenResponse
	json.NewDecoder(genW.Body).Decode(&genResp)
	cliToken := genResp.Token
	t.Logf("✓ Step 4: Generated CLI token")

	// Step 5: Access WITH CLI token (should succeed with 200)
	cliReq := httptest.NewRequest(http.MethodGet, "/protected", nil)
	cliReq.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(cliToken+":")))
	cliW := httptest.NewRecorder()
	protectedHandler(cliW, cliReq)

	if cliW.Code != http.StatusOK {
		t.Fatalf("Step 5 FAILED: CLI token access returned %d (expected 200)", cliW.Code)
	}
	t.Logf("✓ Step 5: Authenticated access with CLI token allowed (200)")

	t.Logf("✓✓✓ ALL STEPS PASSED - Authentication flow is working correctly! ✓✓✓")
}
