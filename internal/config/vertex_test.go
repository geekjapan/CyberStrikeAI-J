package config

import "testing"

func TestVertexBaseURL(t *testing.T) {
	tests := []struct {
		name string
		cfg  OpenAIConfig
		want string
	}{
		{
			name: "vertex openai global default",
			cfg:  OpenAIConfig{Provider: "vertex_openai", VertexProject: "proj-1"},
			want: "https://aiplatform.googleapis.com/v1/projects/proj-1/locations/global/endpoints/openapi",
		},
		{
			name: "vertex alias regional",
			cfg:  OpenAIConfig{Provider: "vertex", VertexProject: "proj-1", VertexLocation: "us-central1"},
			want: "https://us-central1-aiplatform.googleapis.com/v1/projects/proj-1/locations/us-central1/endpoints/openapi",
		},
		{
			name: "vertex claude regional",
			cfg:  OpenAIConfig{Provider: "vertex_claude", VertexProject: "proj-1", VertexLocation: "us-east5"},
			want: "https://us-east5-aiplatform.googleapis.com/v1/projects/proj-1/locations/us-east5/publishers/anthropic/models",
		},
		{
			name: "vertex claude global",
			cfg:  OpenAIConfig{Provider: "vertex_claude", VertexProject: "proj-1", VertexLocation: "global"},
			want: "https://aiplatform.googleapis.com/v1/projects/proj-1/locations/global/publishers/anthropic/models",
		},
		{
			name: "missing project",
			cfg:  OpenAIConfig{Provider: "vertex_openai"},
			want: "",
		},
		{
			name: "non vertex provider",
			cfg:  OpenAIConfig{Provider: "openai", VertexProject: "proj-1"},
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.VertexBaseURL(); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAIChannelVertexRoundTrip(t *testing.T) {
	t.Setenv("TEST_VERTEX_CRED", "/tmp/sa.json")
	ch := AIChannelConfig{
		Name:                  "Vertex",
		Provider:              "vertex_openai",
		Model:                 "google/gemini-2.5-pro",
		VertexProject:         "proj-123",
		VertexLocation:        "global",
		VertexCredentialsFile: "${TEST_VERTEX_CRED}",
	}
	oa := ch.ToOpenAIConfig()
	if oa.VertexProject != "proj-123" || oa.VertexLocation != "global" || oa.VertexCredentialsFile != "/tmp/sa.json" {
		t.Fatalf("unexpected OpenAIConfig: %+v", oa)
	}
	back := AIChannelFromOpenAI("v", "Vertex", oa)
	if back.VertexProject != "proj-123" || back.VertexLocation != "global" || back.VertexCredentialsFile != "/tmp/sa.json" {
		t.Fatalf("unexpected AIChannelConfig: %+v", back)
	}
}
