package voicegw

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientIssueSignsRequest(t *testing.T) {
	const secret = "s3cret"

	var gotBody []byte
	var gotSign string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody = readAll(r)
		gotSign = r.Header.Get("X-Voice-Sign")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Credential{
			Username:   "1700000000:alice",
			Credential: "cred",
			ExpiresAt:  1700000000,
			URLs:       []string{"turn:1.2.3.4:3478?transport=udp"},
			STUNUrls:   []string{"stun:1.2.3.4:3478"},
		})
	}))
	defer srv.Close()

	c := New(srv.URL, secret)
	if c == nil {
		t.Fatal("New returned nil for configured client")
	}
	cred, err := c.Issue(context.Background(), "alice", "user", 3600)
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	if cred.Username != "1700000000:alice" {
		t.Fatalf("unexpected username: %q", cred.Username)
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(gotBody)
	want := hex.EncodeToString(mac.Sum(nil))
	if gotSign != want {
		t.Fatalf("signature mismatch: got %q want %q", gotSign, want)
	}

	var payload map[string]any
	if err := json.Unmarshal(gotBody, &payload); err != nil {
		t.Fatalf("body is not valid json: %v", err)
	}
	if payload["user"] != "alice" || payload["role"] != "user" {
		t.Fatalf("unexpected payload: %v", payload)
	}
}

func TestNewReturnsNilWhenNotConfigured(t *testing.T) {
	if New("", "secret") != nil {
		t.Fatal("expected nil client for empty url")
	}
	if New("http://x", "") != nil {
		t.Fatal("expected nil client for empty secret")
	}
}

func TestIssuePropagatesServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("bad_signature"))
	}))
	defer srv.Close()

	c := New(srv.URL, "secret")
	if _, err := c.Issue(context.Background(), "alice", "user", 60); err == nil {
		t.Fatal("expected error for 401 response")
	}
}

func readAll(r *http.Request) []byte {
	buf := make([]byte, 0, 512)
	tmp := make([]byte, 512)
	for {
		n, err := r.Body.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	return buf
}
