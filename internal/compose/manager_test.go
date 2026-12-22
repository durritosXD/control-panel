package compose

import (
	"os"
	"path/filepath"
	"testing"
)

func TestListStacksAndPathTraversal(t *testing.T) {
	root := t.TempDir()
	jellyfinDir := filepath.Join(root, "jellyfin")
	if err := os.MkdirAll(jellyfinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jellyfinDir, "docker-compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Hidden dir and non-compose dir should be ignored.
	_ = os.MkdirAll(filepath.Join(root, ".hidden"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "empty"), 0o755)

	mgr := NewManager(root, "docker", "unix:///var/run/docker.sock")
	stacks, err := mgr.ListStacks()
	if err != nil {
		t.Fatalf("ListStacks failed: %v", err)
	}
	if len(stacks) != 1 || stacks[0].Name != "jellyfin" {
		t.Fatalf("expected only [jellyfin], got %+v", stacks)
	}

	// Path traversal attempts must fail.
	for _, bad := range []string{"../outside", "..", "jellyfin/sub", "jellyfin\\sub", ""} {
		if _, _, _, err := mgr.ReadFiles(bad); err == nil {
			t.Errorf("expected error for invalid stack name %q", bad)
		}
	}

	// Save & read roundtrip for compose and .env.
	if err := mgr.SaveComposeFile("jellyfin", "services:\n  app:\n    image: alpine\n"); err != nil {
		t.Fatalf("SaveComposeFile failed: %v", err)
	}
	if err := mgr.SaveEnvFile("jellyfin", "TZ=Asia/Kolkata\n"); err != nil {
		t.Fatalf("SaveEnvFile failed: %v", err)
	}
	_, comp, env, err := mgr.ReadFiles("jellyfin")
	if err != nil {
		t.Fatalf("ReadFiles failed: %v", err)
	}
	if comp == "" || env != "TZ=Asia/Kolkata\n" {
		t.Fatalf("unexpected file contents: comp=%q env=%q", comp, env)
	}
}
