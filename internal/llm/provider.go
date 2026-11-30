package llm

import "strings"

func IsVertexOpenAIProvider(provider string) bool {
	provider = strings.ToLower(strings.TrimSpace(provider))
	return provider == "vertex" || provider == "vertex_ai" || provider == "vertex_openai"
}

func IsVertexClaudeProvider(provider string) bool {
	provider = strings.ToLower(strings.TrimSpace(provider))
	return provider == "vertex_claude" || provider == "vertex_anthropic"
}

func IsVertexProvider(provider string) bool {
	return IsVertexOpenAIProvider(provider) || IsVertexClaudeProvider(provider)
}

func IsClaudeProvider(provider string) bool {
	provider = strings.ToLower(strings.TrimSpace(provider))
	return provider == "claude" || provider == "anthropic" || IsVertexClaudeProvider(provider)
}

// VertexOpenAISafetySettings returns the Gemini safety_settings array with BLOCK_NONE
// for all standard harm categories on Vertex AI's OpenAI-compatible endpoint.
func VertexOpenAISafetySettings() []map[string]string {
	return []map[string]string{
		{"category": "HARM_CATEGORY_HATE_SPEECH", "threshold": "BLOCK_NONE"},
		{"category": "HARM_CATEGORY_DANGEROUS_CONTENT", "threshold": "BLOCK_NONE"},
		{"category": "HARM_CATEGORY_HARASSMENT", "threshold": "BLOCK_NONE"},
		{"category": "HARM_CATEGORY_SEXUALLY_EXPLICIT", "threshold": "BLOCK_NONE"},
		{"category": "HARM_CATEGORY_CIVIC_INTEGRITY", "threshold": "BLOCK_NONE"},
	}
}

// ApplyVertexOpenAISafetySettings ensures fields["google"]["safety_settings"] is set
// to BLOCK_NONE for all standard Gemini harm categories without mutating nested maps.
func ApplyVertexOpenAISafetySettings(fields map[string]any) map[string]any {
	out := make(map[string]any, len(fields)+1)
	for k, v := range fields {
		out[k] = v
	}
	googleMap := map[string]any{}
	if existing, ok := out["google"].(map[string]any); ok {
		for k, v := range existing {
			googleMap[k] = v
		}
	}
	googleMap["safety_settings"] = VertexOpenAISafetySettings()
	out["google"] = googleMap
	return out
}
