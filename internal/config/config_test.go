package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateBind(t *testing.T) {
	for _, value := range []string{"127.0.0.1", "0.0.0.0", "::1", "::", "fe80::1%eth0", "localhost"} {
		if err := validateBind(value); err != nil {
			t.Errorf("validateBind(%q) = %v", value, err)
		}
	}
	for _, value := range []string{"127.0.0.1:8080", "localhost:3000", "[::1]", "1.2.3.4/24", "127.0.0.1 192.168.1.1"} {
		if err := validateBind(value); err == nil {
			t.Errorf("validateBind(%q) = nil, want error", value)
		}
	}
}

func TestLoadRemoveConversationDefaultTrue(t *testing.T) {
	t.Setenv("CHATGPT2API_AUTH_KEY", "test-key")
	cfg, err := Load(filepath.Join(t.TempDir(), "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Account.RemoveConversation {
		t.Fatal("remove_conversation_after_result must default to true")
	}
	if !cfg.Account.AutoDisableMemoryOnImport {
		t.Fatal("auto_disable_memory_on_import must default to true")
	}
	if cfg.Public()["auto_disable_memory_on_import"] != true {
		t.Fatal("public config must expose auto_disable_memory_on_import=true")
	}
	// 保存其他分组时，缺失该字段不能把默认开冲成关
	if _, err := cfg.Update(map[string]any{"refresh_account_interval_minute": 9}); err != nil {
		t.Fatal(err)
	}
	if !cfg.Account.AutoDisableMemoryOnImport || !cfg.Account.RemoveConversation {
		t.Fatal("defaults must survive unrelated settings update")
	}
	if _, err := cfg.Update(map[string]any{"auto_disable_memory_on_import": false}); err != nil {
		t.Fatal(err)
	}
	if cfg.Account.AutoDisableMemoryOnImport {
		t.Fatal("explicit false must be honored")
	}
}

func TestLoadBind(t *testing.T) {
	t.Setenv("CHATGPT2API_AUTH_KEY", "test-key")
	t.Setenv("PORT", "3999")
	path := filepath.Join(t.TempDir(), "config.yaml")

	t.Setenv("BIND_ADDR", " 127.0.0.1 ")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Bind != "127.0.0.1" || cfg.Port != "3999" {
		t.Fatalf("Bind = %q, Port = %q", cfg.Bind, cfg.Port)
	}

	t.Setenv("BIND_ADDR", "127.0.0.1:8080")
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "PORT") {
		t.Fatalf("Load error = %v, want hint about PORT", err)
	}
}
