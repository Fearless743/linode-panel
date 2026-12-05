package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"linode-panel/internal/linode"
)

// TestCreateInstanceWithScript verifies that the request body carries the
// cloud-init user_data (base64-encoded) instead of a separate Lish call.
func TestCreateInstanceWithScript(t *testing.T) {
	var mu sync.Mutex
	var createBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/linode/instances":
			_ = json.NewDecoder(r.Body).Decode(&createBody)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(linode.Instance{
				ID: 42, Label: "web", Status: "running",
				Region: "us-east", Type: "g6-nanode-1", Image: "linode/debian12",
				IPv4: []string{"203.0.113.7"},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	st, err := openTestStore(t)
	if err != nil {
		t.Fatalf("openTestStore: %v", err)
	}
	if _, err := st.CreateUser("alice", "alice123", 1); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	tok, err := st.AddToken(2, "acc", "pat-good")
	if err != nil {
		t.Fatalf("AddToken: %v", err)
	}
	srv2 := New(&fakeAPI{}, st)
	srv2.APIBase = srv.URL
	srv2.BootScriptPollInterval = time.Millisecond
	cookie := loginAs(t, srv2, "alice", "alice123")

	body := `{"token_id":` + strconv.Itoa(tok.ID) + `,"label":"web","region":"us-east","type":"g6-nanode-1","image":"linode/debian12","root_pass":"Secret123!","script":"echo hi"}`
	req := httptest.NewRequest(http.MethodPost, "/api/account/instances", strings.NewReader(body))
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	srv2.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body=%s)", rr.Code, rr.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	meta, ok := createBody["metadata"].(map[string]any)
	if !ok {
		t.Fatalf("create body has no metadata: %v", createBody)
	}
	userData, ok := meta["user_data"].(string)
	if !ok || userData == "" {
		t.Fatalf("metadata.user_data missing or empty: %v", meta)
	}
	decoded, err := base64.StdEncoding.DecodeString(userData)
	if err != nil {
		t.Fatalf("user_data is not valid base64: %v", err)
	}
	if !strings.Contains(string(decoded), "echo hi") {
		t.Fatalf("decoded user_data = %q, want it to contain the script", string(decoded))
	}
}

// TestCreateInstanceWithoutScript verifies no metadata is sent when no script
// is provided.
func TestCreateInstanceWithoutScript(t *testing.T) {
	var mu sync.Mutex
	var createBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/linode/instances":
			_ = json.NewDecoder(r.Body).Decode(&createBody)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(linode.Instance{
				ID: 42, Label: "web", Status: "running",
				Region: "us-east", Type: "g6-nanode-1", Image: "linode/debian12",
				IPv4: []string{"203.0.113.7"},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	st, err := openTestStore(t)
	if err != nil {
		t.Fatalf("openTestStore: %v", err)
	}
	if _, err := st.CreateUser("alice", "alice123", 1); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	tok, err := st.AddToken(2, "acc", "pat-good")
	if err != nil {
		t.Fatalf("AddToken: %v", err)
	}
	srv2 := New(&fakeAPI{}, st)
	srv2.APIBase = srv.URL
	srv2.BootScriptPollInterval = time.Millisecond
	cookie := loginAs(t, srv2, "alice", "alice123")

	body := `{"token_id":` + strconv.Itoa(tok.ID) + `,"label":"web","region":"us-east","type":"g6-nanode-1","image":"linode/debian12","root_pass":"Secret123!"}`
	req := httptest.NewRequest(http.MethodPost, "/api/account/instances", strings.NewReader(body))
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	srv2.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body=%s)", rr.Code, rr.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	if _, ok := createBody["metadata"]; ok {
		t.Fatalf("create body should not have metadata when no script: %v", createBody)
	}
}

// TestScriptRunState verifies the boot-script run state transitions from
// pending to success when the instance reaches "running".
func TestScriptRunState(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(linode.Instance{
			ID: 42, Label: "web", Status: "running",
			Region: "us-east", Type: "g6-nanode-1", Image: "linode/debian12",
			IPv4: []string{"203.0.113.7"},
		})
	}))
	defer srv.Close()

	st, err := openTestStore(t)
	if err != nil {
		t.Fatalf("openTestStore: %v", err)
	}
	if _, err := st.CreateUser("alice", "alice123", 1); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := st.AddToken(2, "acc", "pat-good"); err != nil {
		t.Fatalf("AddToken: %v", err)
	}
	srv2 := New(&fakeAPI{}, st)
	srv2.APIBase = srv.URL
	srv2.BootScriptPollInterval = time.Millisecond

	srv2.startBootScript(42, "pat-good", "echo hi")

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, ok := srv2.bootScriptRun(42)
		if !ok {
			t.Fatalf("no run state recorded")
		}
		if got.State == ScriptRunSuccess {
			return
		}
		if got.State == ScriptRunFailed {
			t.Fatalf("run state = failed: %+v", got)
		}
		time.Sleep(time.Millisecond)
	}
	last, _ := srv2.bootScriptRun(42)
	t.Fatalf("run state never reached success (last: %+v)", last)
}
