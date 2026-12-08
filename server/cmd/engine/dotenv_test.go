package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadEnvFile(t *testing.T) {
	root := t.TempDir()
	server := filepath.Join(root, "server")
	if err := os.Mkdir(server, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("ENGINE_TEST_A=from-file\nENGINE_TEST_B=from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENGINE_TEST_B", "from-env")
	t.Chdir(server)

	file, err := loadEnvFile()
	if err != nil || file != "../.env" {
		t.Fatalf("loaded %q, %v", file, err)
	}
	t.Cleanup(func() { os.Unsetenv("ENGINE_TEST_A") })
	if os.Getenv("ENGINE_TEST_A") != "from-file" {
		t.Fatal("file value not loaded")
	}
	if os.Getenv("ENGINE_TEST_B") != "from-env" {
		t.Fatal("an existing variable was overridden")
	}

	t.Chdir(t.TempDir())
	if file, err := loadEnvFile(); file != "" || err != nil {
		t.Fatalf("no file: %q, %v", file, err)
	}
}
