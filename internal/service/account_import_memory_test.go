package service

import (
	"context"
	"encoding/json"
	stdhttp "net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/basketikun/chatgpt2api/internal/config"
	"github.com/basketikun/chatgpt2api/internal/repository"
)

// 导入账号时自动关闭记忆：开关开则调 m3m 关闭，关则不调；失败不阻塞导入。
func TestAddAutoDisableMemoryOnImport(t *testing.T) {
	for _, tc := range []struct {
		name        string
		enabled     bool
		wantPatches int
	}{
		{"开关开自动关闭记忆", true, 1},
		{"开关关不自动关闭", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			patches := 0
			memoryState := true
			backend := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch {
				case r.Method == stdhttp.MethodPost && r.URL.Path == "/backend-api/conversation/init":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"limits_progress": []map[string]any{{"feature_name": "image_gen", "remaining": 25, "reset_after": ""}},
					})
				case r.Method == stdhttp.MethodGet && r.URL.Path == "/backend-api/accounts/check/v4-2023-04-27":
					_ = json.NewEncoder(w).Encode(map[string]any{"accounts": map[string]any{}})
				case r.Method == stdhttp.MethodPatch && r.URL.Path == "/backend-api/settings/account_user_setting":
					if r.URL.Query().Get("feature") == "m3m" {
						patches++
						memoryState = r.URL.Query().Get("value") == "true"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"m3m": memoryState})
				case r.Method == stdhttp.MethodGet && r.URL.Path == "/backend-api/settings/user":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"settings": map[string]any{"m3m": memoryState, "m3m_opted_out": !memoryState},
					})
				default:
					w.WriteHeader(stdhttp.StatusNotFound)
				}
			}))
			defer backend.Close()

			repo, err := repository.Open("sqlite:///" + filepath.Join(t.TempDir(), "import-memory.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = repo.Close() })
			cfg := &config.Config{Account: config.AccountSettings{AutoDisableMemoryOnImport: tc.enabled}}
			accounts := NewAccountService(repo, NewProxyService(cfg)).WithUpstreamBaseURLs(backend.URL, "")

			token := makeJWT("import@example.com", "plus", "client", time.Now().Add(48*time.Hour))
			added, _, _, _, err := accounts.Add(context.Background(), []repository.Account{{AccessToken: token}})
			if err != nil {
				t.Fatalf("Add err=%v", err)
			}
			if added != 1 {
				t.Fatalf("added=%d want 1", added)
			}
			mu.Lock()
			defer mu.Unlock()
			if patches != tc.wantPatches {
				t.Fatalf("m3m patches=%d want %d", patches, tc.wantPatches)
			}
			if tc.enabled && memoryState {
				t.Fatal("memory should be disabled after import")
			}
		})
	}
}
