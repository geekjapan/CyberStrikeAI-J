package multiagent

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
	"strings"
	"testing"
	"time"

	"cyberstrike-ai/internal/agentruntime"
	"cyberstrike-ai/internal/config"
	"go.uber.org/zap"
	"path/filepath"
)

func writePiTestServiceAccount(t *testing.T, tokenURL string) string {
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

func TestPiModelInstructionRoleCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name, provider, url, profile, model, api string
		systemOnly                               bool
	}{
		{"gateway", "openai", "https://gateway.example/v1", "auto", "fixture", "openai-completions", true},
		{"deepseek gateway", "openai", "https://gateway.example/v1", "deepseek_compat", "fixture", "openai-completions", true},
		{"local", "openai_compatible", "http://localhost:8000/v1", "auto", "fixture", "openai-completions", true},
		{"official", "openai", "https://api.openai.com/v1/", "auto", "o3", "openai-completions", false},
		{"default endpoint", "openai", "", "auto", "o3", "openai-completions", false},
		{"official with deepseek profile", "openai", "https://api.openai.com/v1", "deepseek_compat", "fixture", "openai-completions", true},
		{"responses", "openai", "https://api.openai.com/v1", "auto", "gpt-6.1-sol", "openai-responses", false},
		{"anthropic", "claude", "https://api.anthropic.com", "auto", "fixture", "anthropic-messages", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oa := config.OpenAIConfig{Provider: tc.provider, BaseURL: tc.url, Model: tc.model,
				Reasoning: config.OpenAIReasoningConfig{Mode: "on", Effort: "low", Profile: tc.profile}}
			model, err := piModelConfig(oa, nil, "")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if model.API != tc.api || model.Thinking != "low" {
				t.Fatalf("unexpected API or thinking: %+v", model)
			}
			value, set := model.Compat["supportsDeveloperRole"]
			if tc.systemOnly && (!set || value != false) {
				t.Fatalf("compatible endpoint must explicitly use system messages: %+v", model.Compat)
			}
			if !tc.systemOnly && set {
				t.Fatalf("native protocol compatibility must remain SDK-controlled: %+v", model.Compat)
			}
		})
	}
}

func TestPiCompatibleReasoningUsesSystemMessages(t *testing.T) {
	for _, profile := range []string{"auto", "deepseek_compat"} {
		for _, background := range []bool{false, true} {
			name := profile + "/agent"
			if background {
				name = profile + "/background"
			}
			t.Run(name, func(t *testing.T) {
				cfg := piTestConfig(t)
				cfg.OpenAI.Reasoning = config.OpenAIReasoningConfig{Mode: "on", Effort: "low", Profile: profile}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var body struct {
						Messages []struct {
							Role    string
							Content json.RawMessage
						}
						Effort   string `json:"reasoning_effort"`
						Thinking struct{ Type string }
					}
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
						http.Error(w, "invalid request", http.StatusBadRequest)
						return
					}
					for _, message := range body.Messages {
						if message.Role == "developer" {
							w.Header().Set("Content-Type", "application/json")
							w.WriteHeader(http.StatusBadRequest)
							_, _ = w.Write([]byte(`{"message":"developer is not one of ['system', 'assistant', 'user', 'tool', 'function']","type":"invalid_request_error","param":null,"code":"invalid_parameter_error"}`))
							return
						}
					}
					if len(body.Messages) == 0 || body.Messages[0].Role != "system" || !strings.Contains(string(body.Messages[0].Content), "instruction-role fixture") {
						t.Errorf("system instruction missing: %+v", body.Messages)
					}
					if body.Effort != "low" || (profile == "deepseek_compat" && body.Thinking.Type != "enabled") {
						t.Errorf("reasoning was not preserved: %+v", body)
					}
					piReply(w, "", "", nil, "role verified")
				}))
				defer server.Close()
				cfg.OpenAI.BaseURL = server.URL + "/v1"
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				if background {
					model, err := piModelConfig(cfg.OpenAI, nil, "")
					if err != nil {
						t.Fatalf("unexpected error: %v", err)
					}
					result, err := (agentruntime.Pi{WorkerPath: cfg.AgentRuntime.WorkerPath}).Run(ctx, agentruntime.Request{
						RunID: "instruction-role", GenerateOnly: true, SystemPrompt: "instruction-role fixture",
						History: json.RawMessage(`[{"role":"user","content":"Say ok"}]`),
						Model:   model, Tools: []agentruntime.Tool{}, MaxTurns: 1,
					}, nil, nil, nil)
					if err != nil || result == nil || result.Response != "role verified" || result.Status != "completed" {
						t.Fatalf("result=%+v err=%v", result, err)
					}
				} else {
					result, err := RunSingleAgent(ctx, cfg, &cfg.MultiAgent, piTestAgent(cfg, nil), nil, zap.NewNop(), "", "", "Say ok", nil, nil, nil, nil, "instruction-role fixture")
					if err != nil || result == nil || result.Response != "role verified" || result.RuntimeStatus != "completed" {
						t.Fatalf("result=%+v err=%v", result, err)
					}
				}
			})
		}
	}
}

func TestPiModelConfigVertexErrors(t *testing.T) {
	t.Run("missing vertex project and base_url", func(t *testing.T) {
		missingCreds := filepath.Join(t.TempDir(), "does-not-exist.json")
		_, err := piModelConfig(config.OpenAIConfig{
			Provider:              "vertex_claude",
			Model:                 "claude-sonnet-4-5",
			VertexCredentialsFile: missingCreds,
		}, nil, "")
		if err == nil || !strings.Contains(err.Error(), "vertex_project or base_url is required") {
			t.Fatalf("expected missing project/base_url error, got %v", err)
		}
	})

	t.Run("invalid vertex credentials file", func(t *testing.T) {
		missingCreds := filepath.Join(t.TempDir(), "does-not-exist.json")
		_, err := piModelConfig(config.OpenAIConfig{
			Provider:              "vertex_openai",
			Model:                 "google/gemini-2.5-pro",
			VertexProject:         "proj-1",
			VertexLocation:        "global",
			VertexCredentialsFile: missingCreds,
		}, nil, "")
		if err == nil || !strings.Contains(err.Error(), "does-not-exist.json") {
			t.Fatalf("expected credentials error, got %v", err)
		}
	})
}

func TestPiModelConfigVertexOpenAISafetySettings(t *testing.T) {
	// Non-Vertex must not inject google.safety_settings.
	nonVertex, err := piModelConfig(config.OpenAIConfig{
		Provider: "openai",
		BaseURL:  "https://api.openai.com/v1",
		Model:    "gpt-4o",
	}, nil, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, hasGoogle := nonVertex.ExtraFields["google"]; hasGoogle {
		t.Fatalf("non-vertex model should not have google extraFields: %+v", nonVertex.ExtraFields)
	}

	// Vertex OpenAI must inject google.safety_settings with BLOCK_NONE.
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok-pi","token_type":"Bearer","expires_in":3600}`))
	}))
	defer tokenSrv.Close()

	// Use the same service account helper pattern from config/llm tests? Create inline JSON with rsa key?
	// We can just test via a minimal RSA key or check error-free path; let's check if we have crypto/rsa.
	// Instead, let's generate a minimal SA file using a helper in this test.
	saPath := writePiTestServiceAccount(t, tokenSrv.URL)
	oa := config.OpenAIConfig{
		Provider:              "vertex_openai",
		Model:                 "google/gemini-2.5-pro",
		VertexProject:         "proj-1",
		VertexLocation:        "global",
		VertexCredentialsFile: saPath,
		Reasoning: config.OpenAIReasoningConfig{
			ExtraRequestFields: map[string]any{
				"google": map[string]any{"thinking_config": map[string]any{"thinking_budget": 256}},
			},
		},
	}
	model, err := piModelConfig(oa, nil, "")
	if err != nil {
		t.Fatalf("piModelConfig vertex_openai failed: %v", err)
	}
	googleObj, ok := model.ExtraFields["google"].(map[string]any)
	if !ok {
		t.Fatalf("expected google map in ExtraFields, got %#v", model.ExtraFields)
	}
	if googleObj["thinking_config"] == nil {
		t.Fatalf("expected existing google.thinking_config preserved: %#v", googleObj)
	}
	settings, ok := googleObj["safety_settings"].([]map[string]string)
	if !ok || len(settings) != 5 {
		t.Fatalf("expected 5 safety_settings entries, got %#v", googleObj["safety_settings"])
	}
	for _, s := range settings {
		if s["threshold"] != "BLOCK_NONE" {
			t.Fatalf("expected BLOCK_NONE, got %+v", s)
		}
	}
	// Original config must not be mutated.
	origGoogle := oa.Reasoning.ExtraRequestFields["google"].(map[string]any)
	if _, mutated := origGoogle["safety_settings"]; mutated {
		t.Fatalf("original ExtraRequestFields.google was mutated: %+v", origGoogle)
	}

	// End-to-end Pi worker request must send google.safety_settings in the HTTP JSON body.
	var gotBody map[string]any
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		piReply(w, "", "", nil, "vertex ok")
	}))
	defer apiSrv.Close()

	cfg := piTestConfig(t)
	cfg.OpenAI = oa
	cfg.OpenAI.BaseURL = apiSrv.URL + "/v1/projects/proj-1/locations/global/endpoints/openapi"
	piModel, err := piModelConfig(cfg.OpenAI, nil, "")
	if err != nil {
		t.Fatalf("piModelConfig with BaseURL failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	result, err := (agentruntime.Pi{WorkerPath: cfg.AgentRuntime.WorkerPath}).Run(ctx, agentruntime.Request{
		RunID:        "vertex-safety-e2e",
		GenerateOnly: true,
		SystemPrompt: "test",
		History:      json.RawMessage(`[{"role":"user","content":"Say ok"}]`),
		Model:        piModel,
		Tools:        []agentruntime.Tool{},
		MaxTurns:     1,
	}, nil, nil, nil)
	if err != nil || result == nil || result.Response != "vertex ok" {
		t.Fatalf("Pi.Run failed: result=%+v err=%v", result, err)
	}
	gotGoogle, ok := gotBody["google"].(map[string]any)
	if !ok {
		t.Fatalf("expected google object in HTTP body, got %#v", gotBody)
	}
	if gotGoogle["thinking_config"] == nil {
		t.Fatalf("expected thinking_config in HTTP body, got %#v", gotGoogle)
	}
	gotSettings, ok := gotGoogle["safety_settings"].([]any)
	if !ok || len(gotSettings) != 5 {
		t.Fatalf("expected 5 safety_settings in HTTP body, got %#v", gotGoogle["safety_settings"])
	}
	for _, item := range gotSettings {
		entry, _ := item.(map[string]any)
		if entry["threshold"] != "BLOCK_NONE" {
			t.Fatalf("expected BLOCK_NONE in HTTP body, got %#v", entry)
		}
	}
}
