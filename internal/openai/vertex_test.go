package openai

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cyberstrike-ai/internal/config"
	"errors"
)

func writeTestServiceAccount(t *testing.T, tokenURL string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal pkcs8: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	raw, err := json.Marshal(map[string]any{
		"type":         "service_account",
		"project_id":   "proj-1",
		"private_key":  string(pemBytes),
		"client_email": "test@proj-1.iam.gserviceaccount.com",
		"token_uri":    tokenURL,
	})
	if err != nil {
		t.Fatalf("marshal sa: %v", err)
	}
	p := filepath.Join(t.TempDir(), "sa.json")
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatalf("write sa: %v", err)
	}
	return p
}

func TestVertexOpenAIChatCompletion(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok-openai","token_type":"Bearer","expires_in":3600}`))
	}))
	defer tokenSrv.Close()

	var gotAuth, gotPath string
	var gotBody map[string]any
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer apiSrv.Close()

	saPath := writeTestServiceAccount(t, tokenSrv.URL)
	client := NewClient(&config.OpenAIConfig{
		Provider:              "vertex_openai",
		BaseURL:               apiSrv.URL + "/v1/projects/proj-1/locations/global/endpoints/openapi",
		Model:                 "google/gemini-2.5-pro",
		VertexProject:         "proj-1",
		VertexLocation:        "global",
		VertexCredentialsFile: saPath,
	}, nil, nil)

	var out map[string]any
	err := client.ChatCompletion(context.Background(), map[string]any{
		"model":    "google/gemini-2.5-pro",
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	}, &out)
	if err != nil {
		t.Fatalf("ChatCompletion failed: %v", err)
	}
	if gotAuth != "Bearer tok-openai" {
		t.Fatalf("got Authorization %q, want Bearer tok-openai", gotAuth)
	}
	if !strings.HasSuffix(gotPath, "/endpoints/openapi/chat/completions") {
		t.Fatalf("unexpected path %q", gotPath)
	}
	assertVertexBlockNoneSafetySettings(t, gotBody)
}

func assertVertexBlockNoneSafetySettings(t *testing.T, body map[string]any) {
	t.Helper()
	googleObj, ok := body["google"].(map[string]any)
	if !ok {
		t.Fatalf("expected google object in payload, got %#v", body["google"])
	}
	rawSettings, ok := googleObj["safety_settings"].([]any)
	if !ok || len(rawSettings) != 5 {
		t.Fatalf("expected 5 safety_settings entries, got %#v", googleObj["safety_settings"])
	}
	want := map[string]bool{
		"HARM_CATEGORY_HATE_SPEECH":       true,
		"HARM_CATEGORY_DANGEROUS_CONTENT": true,
		"HARM_CATEGORY_HARASSMENT":        true,
		"HARM_CATEGORY_SEXUALLY_EXPLICIT": true,
		"HARM_CATEGORY_CIVIC_INTEGRITY":   true,
	}
	for _, item := range rawSettings {
		entry, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("unexpected safety_settings item: %#v", item)
		}
		if entry["threshold"] != "BLOCK_NONE" {
			t.Fatalf("expected BLOCK_NONE threshold, got %#v", entry)
		}
		cat, _ := entry["category"].(string)
		delete(want, cat)
	}
	if len(want) != 0 {
		t.Fatalf("missing safety categories: %v", want)
	}
}

func TestVertexOpenAIStreamAndNonVertexSafetySettings(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok-openai","token_type":"Bearer","expires_in":3600}`))
	}))
	defer tokenSrv.Close()

	var gotBodies []map[string]any
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		gotBodies = append(gotBodies, body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer apiSrv.Close()

	saPath := writeTestServiceAccount(t, tokenSrv.URL)
	vertexClient := NewClient(&config.OpenAIConfig{
		Provider:              "vertex",
		BaseURL:               apiSrv.URL + "/v1/projects/proj-1/locations/global/endpoints/openapi",
		Model:                 "google/gemini-2.5-pro",
		VertexCredentialsFile: saPath,
	}, nil, nil)

	payload := map[string]any{
		"model":    "google/gemini-2.5-pro",
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
		"google":   map[string]any{"thinking_config": map[string]any{"thinking_budget": 512}},
	}
	if _, err := vertexClient.ChatCompletionStream(context.Background(), payload, nil); err != nil {
		t.Fatalf("ChatCompletionStream failed: %v", err)
	}
	if _, _, _, err := vertexClient.ChatCompletionStreamWithToolCalls(context.Background(), payload, nil); err != nil {
		t.Fatalf("ChatCompletionStreamWithToolCalls failed: %v", err)
	}
	if len(gotBodies) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(gotBodies))
	}
	for i, body := range gotBodies {
		assertVertexBlockNoneSafetySettings(t, body)
		googleObj := body["google"].(map[string]any)
		if googleObj["thinking_config"] == nil {
			t.Fatalf("request %d lost existing google.thinking_config", i)
		}
	}

	// Non-Vertex provider must not inject google.safety_settings.
	nonVertexClient := NewClient(&config.OpenAIConfig{
		Provider: "openai",
		APIKey:   "sk-test",
		BaseURL:  apiSrv.URL + "/v1",
		Model:    "gpt-4o",
	}, nil, nil)
	if _, err := nonVertexClient.ChatCompletionStream(context.Background(), map[string]any{
		"model":    "gpt-4o",
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	}, nil); err != nil {
		t.Fatalf("non-vertex ChatCompletionStream failed: %v", err)
	}
	if _, hasGoogle := gotBodies[2]["google"]; hasGoogle {
		t.Fatalf("non-vertex request should not have google field: %#v", gotBodies[2])
	}
}

func TestVertexClaudeChatCompletion(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok-claude","token_type":"Bearer","expires_in":3600}`))
	}))
	defer tokenSrv.Close()

	var gotAuth, gotAPIKey, gotPath string
	var gotBody map[string]any
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("x-api-key")
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","model":"claude-sonnet-4-5","content":[{"type":"text","text":"hello"}]}`))
	}))
	defer apiSrv.Close()

	saPath := writeTestServiceAccount(t, tokenSrv.URL)
	client := NewClient(&config.OpenAIConfig{
		Provider:              "vertex_claude",
		BaseURL:               apiSrv.URL + "/v1/projects/proj-1/locations/us-east5/publishers/anthropic/models",
		Model:                 "claude-sonnet-4-5",
		VertexProject:         "proj-1",
		VertexLocation:        "us-east5",
		VertexCredentialsFile: saPath,
	}, nil, nil)

	var out map[string]any
	err := client.ChatCompletion(context.Background(), map[string]any{
		"model":    "claude-sonnet-4-5",
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	}, &out)
	if err != nil {
		t.Fatalf("ChatCompletion failed: %v", err)
	}
	if gotAuth != "Bearer tok-claude" {
		t.Fatalf("got Authorization %q, want Bearer tok-claude", gotAuth)
	}
	if gotAPIKey != "" {
		t.Fatalf("expected empty x-api-key, got %q", gotAPIKey)
	}
	if !strings.HasSuffix(gotPath, "/publishers/anthropic/models/claude-sonnet-4-5:rawPredict") {
		t.Fatalf("unexpected path %q", gotPath)
	}
	if _, hasModel := gotBody["model"]; hasModel {
		t.Fatalf("expected model to be omitted from Vertex rawPredict body")
	}
	if gotBody["anthropic_version"] != "vertex-2023-10-16" {
		t.Fatalf("unexpected anthropic_version: %v", gotBody["anthropic_version"])
	}
}

func TestVertexClaudeStreamAndError(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok-claude","token_type":"Bearer","expires_in":3600}`))
	}))
	defer tokenSrv.Close()

	t.Run("streamRawPredict", func(t *testing.T) {
		var gotPath string
		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hi \"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"there\"}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
		}))
		defer apiSrv.Close()

		saPath := writeTestServiceAccount(t, tokenSrv.URL)
		client := NewClient(&config.OpenAIConfig{
			Provider:              "vertex_claude",
			BaseURL:               apiSrv.URL + "/v1/projects/proj-1/locations/global/publishers/anthropic/models",
			Model:                 "claude-sonnet-4-5",
			VertexCredentialsFile: saPath,
		}, nil, nil)

		var chunks []string
		full, err := client.ChatCompletionStream(context.Background(), map[string]any{
			"model":    "claude-sonnet-4-5",
			"messages": []map[string]string{{"role": "user", "content": "hi"}},
		}, func(delta string) error {
			chunks = append(chunks, delta)
			return nil
		})
		if err != nil {
			t.Fatalf("ChatCompletionStream failed: %v", err)
		}
		if !strings.HasSuffix(gotPath, "/publishers/anthropic/models/claude-sonnet-4-5:streamRawPredict") {
			t.Fatalf("unexpected path %q", gotPath)
		}
		if full != "hi there" || strings.Join(chunks, "") != "hi there" {
			t.Fatalf("unexpected stream output: full=%q chunks=%v", full, chunks)
		}
	})

	t.Run("non-2xx returns APIError", func(t *testing.T) {
		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Permission denied"}}`))
		}))
		defer apiSrv.Close()

		saPath := writeTestServiceAccount(t, tokenSrv.URL)
		client := NewClient(&config.OpenAIConfig{
			Provider:              "vertex_claude",
			BaseURL:               apiSrv.URL + "/v1/projects/proj-1/locations/global/publishers/anthropic/models",
			Model:                 "claude-sonnet-4-5",
			VertexCredentialsFile: saPath,
		}, nil, nil)

		var out map[string]any
		err := client.ChatCompletion(context.Background(), map[string]any{
			"model":    "claude-sonnet-4-5",
			"messages": []map[string]string{{"role": "user", "content": "hi"}},
		}, &out)
		apiErr, ok := err.(*APIError)
		if !ok || apiErr.StatusCode != http.StatusForbidden {
			t.Fatalf("expected *APIError 403, got %T: %v", err, err)
		}
	})
}

func TestVertexClaudeNon2xxReturnsAPIError(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok-claude","token_type":"Bearer","expires_in":3600}`))
	}))
	defer tokenSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":403,"message":"permission denied"}}`))
	}))
	defer apiSrv.Close()

	saPath := writeTestServiceAccount(t, tokenSrv.URL)
	client := NewClient(&config.OpenAIConfig{
		Provider:              "vertex_claude",
		BaseURL:               apiSrv.URL + "/v1/projects/proj-1/locations/us-east5/publishers/anthropic/models",
		Model:                 "claude-sonnet-4-5",
		VertexProject:         "proj-1",
		VertexLocation:        "us-east5",
		VertexCredentialsFile: saPath,
	}, nil, nil)

	payload := map[string]any{
		"model":    "claude-sonnet-4-5",
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	}

	var out map[string]any
	err := client.ChatCompletion(context.Background(), payload, &out)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden || !strings.Contains(apiErr.Body, "permission denied") {
		t.Fatalf("ChatCompletion expected APIError 403, got %v", err)
	}

	_, err = client.claudeNativeChatCompletionStream(context.Background(), payload, nil)
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden || !strings.Contains(apiErr.Body, "permission denied") {
		t.Fatalf("claudeNativeChatCompletionStream expected APIError 403, got %v", err)
	}
}
