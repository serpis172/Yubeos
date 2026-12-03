package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// The patterns are only worth something if the websocket library really accepts / refuses with them.
func TestOriginPatternsAgainstWebsocketAccept(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			OriginPatterns: originPatterns([]string{"nas.local", "::1", "*.example.com"}, false),
		})
		if err == nil {
			_ = c.Close(websocket.StatusNormalClosure, "")
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	try := func(origin string) bool {
		h := http.Header{}
		if origin != "" {
			h.Set("Origin", origin)
		}
		c, _, err := websocket.Dial(ctx, "ws"+srv.URL[len("http"):], &websocket.DialOptions{HTTPHeader: h})
		if err == nil {
			c.CloseNow()
		}
		return err == nil
	}
	for _, o := range []string{"https://nas.local", "https://nas.local:8443", "http://[::1]:8080", "https://a.example.com:9000", ""} {
		if !try(o) {
			t.Errorf("origin %q refused", o)
		}
	}
	for _, o := range []string{"https://evil.test", "https://nas.local.evil.test", "http://[::2]:8080", "null", "https://example.com.evil.test"} {
		if try(o) {
			t.Errorf("origin %q accepted", o)
		}
	}
}

func TestOriginPatternsDemo(t *testing.T) {
	got := originPatterns(nil, true)
	want := []string{"localhost", "localhost:*", "127.0.0.1", "127.0.0.1:*", `\[::1\]`, `\[::1\]:*`}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
}
