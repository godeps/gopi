package extension

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/godeps/gopi/internal/util/platform"
)

// Materialize writes a PXB extension module under dir and builds its binary.
// mainGo must be a complete package main that uses ext/phi.
// dir becomes the extension directory (contains phi.yaml + binary).
func Materialize(ctx context.Context, dir, name, version, mainGo string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	phiRoot, err := moduleRoot()
	if err != nil {
		return err
	}
	mod := fmt.Sprintf(
		"module %s\n\ngo 1.26.3\n\nrequire github.com/godeps/gopi v0.0.0\n\nreplace github.com/godeps/gopi => %s\n",
		name,
		filepath.ToSlash(phiRoot),
	)
	//nolint:gosec // G306: throwaway generated test module files
	if err := os.WriteFile(
		filepath.Join(dir, "go.mod"),
		[]byte(mod),
		0o644,
	); err != nil {
		return err
	}
	//nolint:gosec // G306: throwaway generated test module files
	if err := os.WriteFile(
		filepath.Join(dir, "main.go"),
		[]byte(mainGo),
		0o644,
	); err != nil {
		return err
	}
	// The generated fixture is a consumer of this exact source tree.
	// Seed the committed module checksums so cached dependencies can be
	// verified offline without repeatedly fetching the public sumdb tree.
	// Missing checksums are still handled by the Go toolchain.
	sums, err := os.ReadFile(filepath.Join(phiRoot, "go.sum"))
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, "go.sum"), sums, 0600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "go", "mod", "tidy")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go mod tidy: %w\n%s", err, out)
	}
	bin := platform.ExecutableName("extbin")
	// Generated extension modules are not VCS working copies.
	cmd = exec.CommandContext(ctx, "go", "build", "-buildvcs=false", "-o", bin, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build: %w\n%s", err, out)
	}
	yaml := fmt.Sprintf("name: %s\nversion: %q\nexec: ./%s\n", name, version, bin)
	//nolint:gosec // G306: throwaway generated test module files
	return os.WriteFile(
		filepath.Join(dir, "phi.yaml"),
		[]byte(yaml),
		0o644,
	)
}

func moduleRoot() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", errors.New("extension: runtime.Caller failed")
	}
	// internal/extension/materialize.go → repo root
	return filepath.Abs(filepath.Join(filepath.Dir(file), "../.."))
}
