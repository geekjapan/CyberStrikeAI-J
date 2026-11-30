package llm

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

const vertexCloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"

var (
	vertexCredsMu    sync.Mutex
	vertexCredsCache = make(map[string]*google.Credentials)
)

// VertexAccessToken returns a valid GCP OAuth2 access token for Vertex AI.
// If credentialsFile is non-empty, it loads credentials from that JSON file
// (e.g. service-account.json). Otherwise it uses Application Default Credentials
// (e.g. `gcloud auth application-default login` or GOOGLE_APPLICATION_CREDENTIALS).
func VertexAccessToken(ctx context.Context, credentialsFile string) (string, error) {
	creds, err := vertexCredentials(ctx, credentialsFile)
	if err != nil {
		return "", err
	}
	tok, err := creds.TokenSource.Token()
	if err != nil {
		return "", fmt.Errorf("vertex ai token: %w", err)
	}
	if strings.TrimSpace(tok.AccessToken) == "" {
		return "", fmt.Errorf("vertex ai token is empty")
	}
	return tok.AccessToken, nil
}

// VertexProjectFromCredentials returns the project ID embedded in the resolved
// GCP credentials, or "" if unavailable.
func VertexProjectFromCredentials(ctx context.Context, credentialsFile string) string {
	creds, err := vertexCredentials(ctx, credentialsFile)
	if err != nil || creds == nil {
		return ""
	}
	return strings.TrimSpace(creds.ProjectID)
}

func vertexCredentials(ctx context.Context, credentialsFile string) (*google.Credentials, error) {
	key := strings.TrimSpace(credentialsFile)
	if key != "" {
		key = expandHomePath(key)
	}

	vertexCredsMu.Lock()
	if cached, ok := vertexCredsCache[key]; ok && cached != nil {
		vertexCredsMu.Unlock()
		return cached, nil
	}
	vertexCredsMu.Unlock()

	var (
		creds *google.Credentials
		err   error
	)
	// Use context.Background() because creds.TokenSource is cached and reused across requests.
	if key != "" {
		var raw []byte
		if strings.HasPrefix(key, "{") {
			raw = []byte(key)
		} else {
			raw, err = os.ReadFile(key)
			if err != nil {
				return nil, fmt.Errorf("read vertex credentials file %q: %w", key, err)
			}
		}
		creds, err = google.CredentialsFromJSON(context.Background(), raw, vertexCloudPlatformScope)
		if err != nil {
			if strings.HasPrefix(key, "{") {
				return nil, fmt.Errorf("parse vertex credentials json: %w", err)
			}
			return nil, fmt.Errorf("parse vertex credentials file %q: %w", key, err)
		}
	} else {
		creds, err = google.FindDefaultCredentials(context.Background(), vertexCloudPlatformScope)
		if err != nil {
			return nil, fmt.Errorf("vertex application default credentials (run `gcloud auth application-default login` or set vertex_credentials_file): %w", err)
		}
	}

	// Wrap with ReuseTokenSource so concurrent callers share cached tokens safely.
	creds.TokenSource = oauth2.ReuseTokenSource(nil, creds.TokenSource)

	vertexCredsMu.Lock()
	vertexCredsCache[key] = creds
	vertexCredsMu.Unlock()
	return creds, nil
}

func expandHomePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
