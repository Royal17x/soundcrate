package source

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDirectDownloadStream(t *testing.T) {
	audio := []byte("ID3\x04\x00\x00\x00\x00\x00\x00sound")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/audio.mp3", http.StatusFound)
		case "/audio.mp3":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(audio)
		case "/html.mp3":
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprint(w, "<html>some error</html>")
		case "/truncated.mp3":
			w.Header().Set("Content-Length", "36")
			_, _ = w.Write(audio)
		}
	}))
	defer server.Close()
	for _, tc := range []struct {
		path string
		max  int64
		ok   bool
	}{
		{"/redirect", 64, true},
		{"/html.mp3", 64, false},
		{"/truncated.mp3", 64, false},
		{"/audio.mp3", 10, false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			adapter := Direct{Client: server.Client(), MaxBytes: tc.max}
			var out bytes.Buffer
			num, err := adapter.Download(t.Context(), server.URL+tc.path, &out, nil)
			if (err == nil) != tc.ok {
				t.Fatalf("got %d bytes, error %v", num, err)
			}
			if tc.ok && !bytes.Equal(out.Bytes(), audio) {
				t.Fatalf("downloaded payload %q", out.Bytes())
			}
		})
	}
}
