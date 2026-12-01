package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// indexShell — минимальная копия index.html: тест узнаёт её по id="root".
const indexShell = `<!doctype html><html lang="ru"><body><div id="root"></div></body></html>`

// stubFS повторяет структуру реальной сборки: index.html, service worker,
// манифест, хешированные ассеты и иконки.
func stubFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":           {Data: []byte(indexShell)},
		"sw.js":                {Data: []byte(`self.addEventListener("install", () => {});`)},
		"manifest.webmanifest": {Data: []byte(`{"name":"Bellhop"}`)},
		"assets/index-abc.js":  {Data: []byte("console.log(1);")},
		"assets/index-abc.css": {Data: []byte("body{margin:0}")},
		"icon-192.png":         {Data: []byte("png")},
	}
}

func TestNewHandler(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		method     string
		path       string
		wantStatus int
		wantShell  bool
		wantCache  string
	}{
		{
			name:       "root serves the SPA shell",
			method:     http.MethodGet,
			path:       "/",
			wantStatus: http.StatusOK,
			wantShell:  true,
			wantCache:  cacheNoCache,
		},
		{
			name:       "unknown extensionless path falls back to the shell",
			method:     http.MethodGet,
			path:       "/servers/42",
			wantStatus: http.StatusOK,
			wantShell:  true,
			wantCache:  cacheNoCache,
		},
		{
			name:       "missing asset is not the shell",
			method:     http.MethodGet,
			path:       "/assets/nope.js",
			wantStatus: http.StatusNotFound,
			wantCache:  "",
		},
		{
			name:       "missing file with an extension is not the shell",
			method:     http.MethodGet,
			path:       "/favicon.ico",
			wantStatus: http.StatusNotFound,
			wantCache:  "",
		},
		{
			name:       "asset is immutable",
			method:     http.MethodGet,
			path:       "/assets/index-abc.js",
			wantStatus: http.StatusOK,
			wantCache:  cacheImmutable,
		},
		{
			name:       "stylesheet is immutable",
			method:     http.MethodGet,
			path:       "/assets/index-abc.css",
			wantStatus: http.StatusOK,
			wantCache:  cacheImmutable,
		},
		{
			name:       "service worker is not cached",
			method:     http.MethodGet,
			path:       "/sw.js",
			wantStatus: http.StatusOK,
			wantCache:  cacheNoCache,
		},
		{
			name:       "manifest is not cached",
			method:     http.MethodGet,
			path:       "/manifest.webmanifest",
			wantStatus: http.StatusOK,
			wantCache:  cacheNoCache,
		},
		{
			name:       "directory without trailing slash is not listed",
			method:     http.MethodGet,
			path:       "/assets",
			wantStatus: http.StatusNotFound,
			wantCache:  "",
		},
		{
			name:       "nested directory is not listed",
			method:     http.MethodGet,
			path:       "/assets/",
			wantStatus: http.StatusNotFound,
			wantCache:  "",
		},
		{
			name:       "api root is not the shell",
			method:     http.MethodGet,
			path:       "/api",
			wantStatus: http.StatusNotFound,
			wantCache:  "",
		},
		{
			name:       "api subtree is not the shell",
			method:     http.MethodGet,
			path:       "/api/v1/sessions",
			wantStatus: http.StatusNotFound,
			wantCache:  "",
		},
		{
			name:       "post is rejected",
			method:     http.MethodPost,
			path:       "/",
			wantStatus: http.StatusMethodNotAllowed,
			wantCache:  "",
		},
		{
			name:       "head is served without a body",
			method:     http.MethodHead,
			path:       "/",
			wantStatus: http.StatusOK,
			wantCache:  cacheNoCache,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), tt.method, tt.path, http.NoBody)

			newHandler(stubFS()).ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantStatus)
			}
			if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Fatalf("X-Content-Type-Options = %q, want %q", got, "nosniff")
			}
			if got := rec.Header().Get("Cache-Control"); got != tt.wantCache {
				t.Fatalf("Cache-Control = %q, want %q", got, tt.wantCache)
			}
			if got := strings.Contains(rec.Body.String(), `id="root"`); got != tt.wantShell {
				t.Fatalf("served SPA shell = %v, want %v", got, tt.wantShell)
			}
			if tt.wantStatus == http.StatusMethodNotAllowed {
				if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
					t.Fatalf("Allow = %q, want %q", got, "GET, HEAD")
				}
			}
		})
	}
}

func TestHandlerServesManifestWithManifestContentType(t *testing.T) {
	t.Parallel()

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/manifest.webmanifest", http.NoBody)

	Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got, want := rec.Header().Get("Content-Type"), "application/manifest+json"; got != want {
		t.Fatalf("Content-Type = %q, want %q", got, want)
	}
}
