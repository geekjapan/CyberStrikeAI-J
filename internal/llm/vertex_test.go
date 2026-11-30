package llm

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestProviderHelpers(t *testing.T) {
	for _, p := range []string{"vertex", "vertex_ai", "vertex_openai", " VERTEX_OPENAI "} {
		if !IsVertexOpenAIProvider(p) || !IsVertexProvider(p) || IsVertexClaudeProvider(p) || IsClaudeProvider(p) {
			t.Fatalf("unexpected classification for %q", p)
		}
	}
	for _, p := range []string{"vertex_claude", "vertex_anthropic", " VERTEX_CLAUDE "} {
		if !IsVertexClaudeProvider(p) || !IsVertexProvider(p) || !IsClaudeProvider(p) || IsVertexOpenAIProvider(p) {
			t.Fatalf("unexpected classification for %q", p)
		}
	}
	for _, p := range []string{"", "openai", "openai_compatible"} {
		if IsVertexProvider(p) || IsClaudeProvider(p) {
			t.Fatalf("unexpected classification for %q", p)
		}
	}
	if !IsClaudeProvider("claude") || IsVertexProvider("claude") {
		t.Fatalf("unexpected classification for claude")
	}
}

func TestVertexAccessTokenWithServiceAccountFile(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"vertex-test-token","token_type":"Bearer","expires_in":3600}`))
	}))
	defer tokenSrv.Close()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal pkcs8: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})

	sa := map[string]any{
		"type":                        "service_account",
		"project_id":                  "my-gcp-project",
		"private_key_id":              "key-1",
		"private_key":                 string(pemBytes),
		"client_email":                "test@my-gcp-project.iam.gserviceaccount.com",
		"client_id":                   "123456",
		"auth_uri":                    "https://accounts.google.com/o/oauth2/auth",
		"token_uri":                   tokenSrv.URL,
		"auth_provider_x509_cert_url": "https://www.googleapis.com/oauth2/v1/certs",
	}
	raw, err := json.Marshal(sa)
	if err != nil {
		t.Fatalf("marshal service account: %v", err)
	}

	credPath := filepath.Join(t.TempDir(), "service-account.json")
	if err := os.WriteFile(credPath, raw, 0o600); err != nil {
		t.Fatalf("write service account: %v", err)
	}

	ctx := context.Background()
	tok, err := VertexAccessToken(ctx, credPath)
	if err != nil {
		t.Fatalf("VertexAccessToken failed: %v", err)
	}
	if tok != "vertex-test-token" {
		t.Fatalf("got token %q, want vertex-test-token", tok)
	}
	if got := VertexProjectFromCredentials(ctx, credPath); got != "my-gcp-project" {
		t.Fatalf("got project %q, want my-gcp-project", got)
	}

	// Also verify passing the JSON content directly as a string.
	tokInline, err := VertexAccessToken(ctx, string(raw))
	if err != nil {
		t.Fatalf("VertexAccessToken(inline json) failed: %v", err)
	}
	if tokInline != "vertex-test-token" {
		t.Fatalf("got inline token %q, want vertex-test-token", tokInline)
	}
	if got := VertexProjectFromCredentials(ctx, string(raw)); got != "my-gcp-project" {
		t.Fatalf("got inline project %q, want my-gcp-project", got)
	}
}

func TestVertexAccessTokenMissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.json")
	if _, err := VertexAccessToken(context.Background(), missing); err == nil {
		t.Fatalf("expected error for missing credentials file")
	}
}

func TestApplyVertexOpenAISafetySettings(t *testing.T) {
	origGoogle := map[string]any{
		"thinking_config": map[string]any{"thinking_budget": 1024},
		"safety_settings": []map[string]string{{"category": "HARM_CATEGORY_HATE_SPEECH", "threshold": "BLOCK_LOW_AND_ABOVE"}},
	}
	orig := map[string]any{
		"temperature": 0.2,
		"google":      origGoogle,
	}

	got := ApplyVertexOpenAISafetySettings(orig)
	if got["temperature"] != 0.2 {
		t.Fatalf("lost existing field: %+v", got)
	}
	g, ok := got["google"].(map[string]any)
	if !ok {
		t.Fatalf("expected google map, got %T", got["google"])
	}
	if g["thinking_config"] == nil {
		t.Fatalf("expected existing google subfield to be preserved: %+v", g)
	}
	settings, ok := g["safety_settings"].([]map[string]string)
	if !ok || len(settings) != 5 {
		t.Fatalf("expected 5 safety settings, got %#v", g["safety_settings"])
	}
	wantCats := map[string]bool{
		"HARM_CATEGORY_HATE_SPEECH":       true,
		"HARM_CATEGORY_DANGEROUS_CONTENT": true,
		"HARM_CATEGORY_HARASSMENT":        true,
		"HARM_CATEGORY_SEXUALLY_EXPLICIT": true,
		"HARM_CATEGORY_CIVIC_INTEGRITY":   true,
	}
	for _, s := range settings {
		if s["threshold"] != "BLOCK_NONE" {
			t.Fatalf("expected BLOCK_NONE, got %+v", s)
		}
		delete(wantCats, s["category"])
	}
	if len(wantCats) != 0 {
		t.Fatalf("missing categories: %+v", wantCats)
	}

	// Ensure original map was not mutated.
	origSettings := origGoogle["safety_settings"].([]map[string]string)
	if origSettings[0]["threshold"] != "BLOCK_LOW_AND_ABOVE" {
		t.Fatalf("mutated original google map: %+v", origGoogle)
	}

	// Nil input works cleanly.
	nilGot := ApplyVertexOpenAISafetySettings(nil)
	if _, ok := nilGot["google"].(map[string]any)["safety_settings"]; !ok {
		t.Fatalf("expected safety_settings on nil input, got %+v", nilGot)
	}
}
