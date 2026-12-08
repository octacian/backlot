package gateway

import (
	_ "embed"
	"encoding/json"

	v1 "github.com/octacian/backlot/api/v1"
)

//go:embed loading.html
var loadingPage string

// NewLoadingIntent constructs a static startup effect without allocated ports.
// It deliberately omits the application marker used by aggregate readiness.
func NewLoadingIntent(config v1.CaddyConfig, host, token string) (Intent, error) {
	headers := map[string][]string{"Cache-Control": {"no-store"}, "Backlot-Loading": {"true"}, "Retry-After": {"1"}, "Content-Type": {"text/plain; charset=utf-8"}}
	htmlHeaders := map[string][]string{"Cache-Control": {"no-store"}, "Backlot-Loading": {"true"}, "Retry-After": {"1"}, "Content-Type": {"text/html; charset=utf-8"}, "X-Content-Type-Options": {"nosniff"}}
	children := []any{
		map[string]any{"match": []any{map[string]any{"method": []string{"GET"}, "header_regexp": map[string]any{"Accept": map[string]any{"pattern": `(?i)(^|,)\s*text/html\s*(;\s*q=(1(\.0{0,3})?|0?\.[0-9]*[1-9][0-9]*)\s*)?(,|$)`}}}}, "handle": []any{map[string]any{"handler": "static_response", "status_code": 503, "headers": htmlHeaders, "body": loadingPage}}, "terminal": true},
		map[string]any{"handle": []any{map[string]any{"handler": "static_response", "status_code": 503, "headers": headers, "body": "Service is starting.\n"}}, "terminal": true},
	}
	id := "backlot-" + token
	route, err := json.Marshal(map[string]any{"@id": id, "match": []any{map[string]any{"host": []string{host}}}, "handle": []any{map[string]any{"handler": "subroute", "routes": children}}, "terminal": true})
	return Intent{Endpoint: config.Endpoint, Scope: config.Scope, ID: id, Host: host, Route: route, Loading: true}, err
}
