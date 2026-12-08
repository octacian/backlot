package gateway

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	v1 "github.com/octacian/backlot/api/v1"
	"github.com/octacian/backlot/internal/gateway/gatewaytest"
)

func TestLoadingHTTPTransition(t *testing.T) {
	f := gatewaytest.Start(t, "fixture.test")
	config := v1.CaddyConfig{Endpoint: f.Endpoint, Scope: "backlot", HostAddress: "127.0.0.1"}
	loading, err := NewLoadingIntent(config, "fixture.test", "loading")
	if err != nil {
		t.Fatal(err)
	}
	current := loading
	t.Cleanup(func() {
		if err := Remove(context.Background(), current); err != nil {
			t.Error(err)
		}
	})
	if err := Publish(context.Background(), loading); err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: f.Pool, MinVersion: tls.VersionTLS12}, DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort("127.0.0.1", strconv.Itoa(f.Port)))
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	origin := "https://fixture.test:" + strconv.Itoa(f.Port)
	for _, test := range []struct {
		method, accept string
		html           bool
	}{
		{"GET", "text/html,application/xhtml+xml", true}, {"GET", "text/html;q=0.8", true},
		{"GET", "text/html;q=0", false}, {"GET", "application/json", false}, {"GET", "*/*", false},
		{"HEAD", "text/html", false}, {"POST", "text/html", false},
	} {
		req, err := http.NewRequest(test.method, origin+"/api?original=1", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", test.accept)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != 503 || resp.Header.Get("Backlot-Loading") != "true" || resp.Header.Get("Backlot-Instance") != "" || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("loading contract: %s %s: %v %v", test.method, test.accept, resp, err)
		}
		if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") != test.html {
			t.Fatalf("HTML selection: %+v %v", test, resp.Header)
		}
		if test.method == "HEAD" && len(body) != 0 {
			t.Fatal("HEAD returned a body")
		}
	}
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/login?from=app")
		w.Header().Set("Set-Cookie", "app=1; Secure")
		if r.URL.Path == "/redirect" {
			w.WriteHeader(302)
		} else {
			w.WriteHeader(500)
		}
		_, _ = io.WriteString(w, "application response")
	}))
	defer app.Close()
	_, rawPort, _ := net.SplitHostPort(strings.TrimPrefix(app.URL, "http://"))
	port, _ := strconv.Atoi(rawPort)
	live, err := NewIntent(config, loading.Host, "loading", v1.Publication{Routes: []v1.Route{{Path: "/", Service: "web", Port: "http", Prefix: "preserve"}}}, []v1.PlannedComponent{{Name: "web", Ports: map[string]v1.ServicePort{"http": {Resource: "port"}}}}, map[string]int{"port": port})
	if err != nil {
		t.Fatal(err)
	}
	live.PreviousRoute = loading.Route
	current = live
	if err := Publish(context.Background(), live); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/redirect", "/error"} {
		resp, err := client.Get(origin + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		want := 500
		if path == "/redirect" {
			want = 302
		}
		if err != nil || resp.StatusCode != want || string(body) != "application response" || resp.Header.Get("Backlot-Instance") != loading.Host || resp.Header.Get("Backlot-Loading") != "" || resp.Header.Get("Set-Cookie") != "app=1; Secure" || resp.Header.Get("Location") != "/login?from=app" {
			t.Fatal("application response altered", resp, string(body), err)
		}
	}
	if err := Remove(context.Background(), live); err != nil {
		t.Fatal(err)
	}
	if err := Publish(context.Background(), live); err == nil {
		t.Fatal("missing predecessor silently recreated")
	}
}
