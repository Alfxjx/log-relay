package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestHandlerServesConsoleBundle(t *testing.T) {
	handler := Handler()
	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK || response.Body.Len() == 0 {
			t.Fatalf("GET %s returned status %d and %d bytes", path, response.Code, response.Body.Len())
		}
		return response
	}

	index := get("/").Body.String()
	if !strings.Contains(index, "<lr-console>") {
		t.Fatal("index did not contain the Angular app root")
	}

	assets := regexp.MustCompile(`(?:src|href)="([^"/]+\.(?:js|css))"`).FindAllStringSubmatch(index, -1)
	var hasScript, hasStyle bool
	for _, asset := range assets {
		get("/" + asset[1])
		hasScript = hasScript || strings.HasSuffix(asset[1], ".js")
		hasStyle = hasStyle || strings.HasSuffix(asset[1], ".css")
	}
	if !hasScript || !hasStyle {
		t.Fatal("index did not reference both JavaScript and CSS bundles")
	}
}
