package compose

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var composeFileCandidates = []string{
	"docker-compose.yml",
	"docker-compose.yaml",
	"compose.yml",
	"compose.yaml",
}

// Stack represents a Docker Compose project directory inside APPS_DIR.
type Stack struct {
	Name        string    `json:"name"`
	Dir         string    `json:"dir"`
	ComposeFile string    `json:"compose_file"`
	HasEnv      bool      `json:"has_env"`
	ModTime     time.Time `json:"mod_time"`
}

// Manager discovers and manages Docker Compose stacks inside a single root directory.
// All paths are strictly validated to prevent path traversal outside AppsDir.
type Manager struct {
	appsDir    string
	composeBin string
	dockerHost string
}

// NewManager creates a Compose Manager scoped to appsDir.
func NewManager(appsDir, composeBin, dockerHost string) *Manager {
	if abs, err := filepath.Abs(appsDir); err == nil {
		appsDir = abs
	}
	return &Manager{
		appsDir:    appsDir,
		composeBin: composeBin,
		dockerHost: dockerHost,
	}
}

// AppsDir returns the configured root directory for Compose stacks.
func (m *Manager) AppsDir() string {
	return m.appsDir
}

// ListStacks scans immediate subdirectories of AppsDir for Compose files.
func (m *Manager) ListStacks() ([]Stack, error) {
	entries, err := os.ReadDir(m.appsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	var stacks []Stack
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		dir := filepath.Join(m.appsDir, entry.Name())
		composeFile := findComposeFile(dir)
		if composeFile == "" {
			continue
		}
		info, _ := os.Stat(filepath.Join(dir, composeFile))
		var modTime time.Time
		if info != nil {
			modTime = info.ModTime()
		}
		_, envErr := os.Stat(filepath.Join(dir, ".env"))
		stacks = append(stacks, Stack{
			Name:        entry.Name(),
			Dir:         dir,
			ComposeFile: composeFile,
			HasEnv:      envErr == nil,
			ModTime:     modTime,
		})
	}

	sort.Slice(stacks, func(i, j int) bool {
		return stacks[i].Name < stacks[j].Name
	})
	return stacks, nil
}

// ReadFiles returns the Compose file content and optional .env content for a stack.
func (m *Manager) ReadFiles(name string) (Stack, string, string, error) {
	stack, err := m.resolveStack(name)
	if err != nil {
		return Stack{}, "", "", err
	}
	composeBytes, err := os.ReadFile(filepath.Join(stack.Dir, stack.ComposeFile))
	if err != nil {
		return Stack{}, "", "", err
	}
	envContent := ""
	if b, err := os.ReadFile(filepath.Join(stack.Dir, ".env")); err == nil {
		envContent = string(b)
	}
	return stack, string(composeBytes), envContent, nil
}

// SaveComposeFile atomically overwrites the stack's compose file (keeping size bounded).
func (m *Manager) SaveComposeFile(name, content string) error {
	if len(content) > 512*1024 {
		return errors.New("compose file exceeds 512 KiB limit")
	}
	stack, err := m.resolveStack(name)
	if err != nil {
		return err
	}
	target := filepath.Join(stack.Dir, stack.ComposeFile)
	return writeAtomic(target, []byte(content), 0o644)
}

// SaveEnvFile atomically writes the stack's .env file with restrictive permissions.
func (m *Manager) SaveEnvFile(name, content string) error {
	if len(content) > 128*1024 {
		return errors.New(".env file exceeds 128 KiB limit")
	}
	stack, err := m.resolveStack(name)
	if err != nil {
		return err
	}
	target := filepath.Join(stack.Dir, ".env")
	return writeAtomic(target, []byte(content), 0o600)
}

// RunAction executes an allowlisted docker compose command inside the stack directory.
// Never invokes a shell; passes explicit arguments to exec.CommandContext.
func (m *Manager) RunAction(ctx context.Context, name, action string) (string, error) {
	stack, err := m.resolveStack(name)
	if err != nil {
		return "", err
	}

	var args []string
	switch action {
	case "up":
		args = []string{"compose", "-f", stack.ComposeFile, "up", "-d", "--remove-orphans"}
	case "down":
		args = []string{"compose", "-f", stack.ComposeFile, "down"}
	case "restart":
		args = []string{"compose", "-f", stack.ComposeFile, "restart"}
	case "pull":
		args = []string{"compose", "-f", stack.ComposeFile, "pull"}
	case "ps":
		args = []string{"compose", "-f", stack.ComposeFile, "ps"}
	default:
		return "", fmt.Errorf("unsupported compose action: %q", action)
	}

	execCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	cmd := exec.CommandContext(execCtx, m.composeBin, args...)
	cmd.Dir = stack.Dir
	cmd.Env = append(os.Environ(), "DOCKER_HOST="+m.dockerHost)

	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined

	runErr := cmd.Run()
	output := strings.TrimSpace(combined.String())
	if runErr != nil {
		if output == "" {
			output = runErr.Error()
		}
		return output, runErr
	}
	return output, nil
}

func (m *Manager) resolveStack(name string) (Stack, error) {
	if !isValidStackName(name) {
		return Stack{}, errors.New("invalid stack name")
	}
	dir := filepath.Join(m.appsDir, name)
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return Stack{}, err
	}
	rel, err := filepath.Rel(m.appsDir, absDir)
	if err != nil || strings.HasPrefix(rel, "..") || rel == "." || strings.ContainsRune(rel, filepath.Separator) {
		return Stack{}, errors.New("stack path escapes APPS_DIR")
	}
	composeFile := findComposeFile(absDir)
	if composeFile == "" {
		return Stack{}, fmt.Errorf("no compose file found in %s", name)
	}
	_, envErr := os.Stat(filepath.Join(absDir, ".env"))
	return Stack{
		Name:        name,
		Dir:         absDir,
		ComposeFile: composeFile,
		HasEnv:      envErr == nil,
	}, nil
}

func findComposeFile(dir string) string {
	for _, f := range composeFileCandidates {
		if info, err := os.Stat(filepath.Join(dir, f)); err == nil && !info.IsDir() {
			return f
		}
	}
	return ""
}

func isValidStackName(name string) bool {
	if name == "" || len(name) > 80 || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.'
		if !ok {
			return false
		}
	}
	return true
}

func writeAtomic(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".tmp-vpspanel-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}
