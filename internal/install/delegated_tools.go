package install

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/charlesnpx/mise-en-place/internal/config"
	"github.com/charlesnpx/mise-en-place/internal/state"
)

func delegatedToolsRequested(target string) bool {
	return target == "" || target == "all" || target == "claude" || target == "codex" || target == "agy" || target == "tools"
}

func lookPathDelegatedManager(manager string) (string, error) {
	switch manager {
	case "pipx":
		path, err := exec.LookPath("pipx")
		if err != nil {
			return "", fmt.Errorf("pipx not found; install with: brew install pipx && pipx ensurepath")
		}
		return path, nil
	case "uv":
		path, err := exec.LookPath("uv")
		if err != nil {
			return "", fmt.Errorf("uv not found; install with: brew install uv or curl -LsSf https://astral.sh/uv/install.sh | sh")
		}
		return path, nil
	default:
		return "", fmt.Errorf("unsupported delegated tool manager %q", manager)
	}
}

func preflightDelegatedTools(name string, specs []config.DelegatedToolSpec) error {
	checked := map[string]bool{}
	for _, spec := range specs {
		if checked[spec.Manager] {
			continue
		}
		checked[spec.Manager] = true
		if _, err := lookPathDelegatedManager(spec.Manager); err != nil {
			return fmt.Errorf("delegated %s tools: %w", name, err)
		}
	}
	return nil
}

func installDelegatedTools(name string, specs []config.DelegatedToolSpec, checkout delegatedCheckout) ([]state.DelegatedTool, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	if err := preflightDelegatedTools(name, specs); err != nil {
		return nil, err
	}

	records := make([]state.DelegatedTool, 0, len(specs))
	for _, spec := range specs {
		mgrPath, err := lookPathDelegatedManager(spec.Manager)
		if err != nil {
			return nil, fmt.Errorf("delegated %s tools: %w", name, err)
		}
		installSource := checkout.Dir
		var args []string
		var pathHint string
		switch spec.Manager {
		case "pipx":
			args = []string{"install", "--force", installSource}
			pathHint = "pipx ensurepath"
		case "uv":
			args = []string{"tool", "install", "--force", "--reinstall"}
			if spec.Python != "" {
				args = append(args, "--python", spec.Python, "--python-preference", "only-managed")
			}
			args = append(args, installSource)
			pathHint = "uv tool update-shell"
		default:
			return nil, fmt.Errorf("delegated %s tools: unsupported delegated tool manager %q", name, spec.Manager)
		}
		cmd := exec.Command(mgrPath, args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg == "" {
				msg = err.Error()
			}
			return nil, fmt.Errorf("delegated %s tools: %s %s failed: %s", name, spec.Manager, strings.Join(args, " "), msg)
		}
		path, ok := externalToolPath(spec.Executable)
		if !ok {
			return nil, fmt.Errorf("delegated %s tools: %s installed with %s but executable %s is not on PATH; run: %s", name, spec.Package, spec.Manager, spec.Executable, pathHint)
		}
		now := time.Now().UTC()
		records = append(records, state.DelegatedTool{
			Executable:    spec.Executable,
			Path:          path,
			Manager:       spec.Manager,
			Package:       spec.Package,
			Python:        spec.Python,
			InstallSource: installSource,
			Installed:     true,
			InstalledAt:   now,
			VerifiedAt:    now,
		})
		fmt.Printf("installed delegated tool %s via %s at %s\n", spec.Executable, spec.Manager, path)
	}
	return records, nil
}

func uninstallDelegatedTools(skillName string, tools []state.DelegatedTool) {
	if len(tools) == 0 {
		return
	}
	for _, tool := range tools {
		manager := tool.Manager
		if manager == "" {
			manager = "pipx"
		}
		pkg := tool.Package
		if pkg == "" {
			pkg = tool.Executable
		}
		mgrPath, err := exec.LookPath(manager)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warn: delegated %s tools: %s not found; leaving %s package %s installed\n", skillName, manager, manager, pkg)
			continue
		}
		var args []string
		switch manager {
		case "pipx":
			args = []string{"uninstall", pkg}
		case "uv":
			args = []string{"tool", "uninstall", pkg}
		default:
			fmt.Fprintf(os.Stderr, "warn: delegated %s tools: unsupported manager %q; leaving %s installed\n", skillName, manager, pkg)
			continue
		}
		cmd := exec.Command(mgrPath, args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg == "" {
				msg = err.Error()
			}
			fmt.Fprintf(os.Stderr, "warn: delegated %s tools: %s %s failed: %s\n", skillName, manager, strings.Join(args, " "), msg)
			continue
		}
		fmt.Printf("uninstalled delegated tool %s via %s\n", tool.Executable, manager)
	}
}

func supersededDelegatedTools(previous, current []state.DelegatedTool) []state.DelegatedTool {
	type toolKey struct {
		manager string
		pkg     string
	}
	normalize := func(tool state.DelegatedTool) toolKey {
		mgr := tool.Manager
		if mgr == "" {
			mgr = "pipx"
		}
		pkg := tool.Package
		if pkg == "" {
			pkg = tool.Executable
		}
		return toolKey{manager: mgr, pkg: pkg}
	}
	keep := make(map[toolKey]bool, len(current))
	for _, tool := range current {
		keep[normalize(tool)] = true
	}
	var superseded []state.DelegatedTool
	for _, tool := range previous {
		if !keep[normalize(tool)] {
			superseded = append(superseded, tool)
		}
	}
	return superseded
}

func delegatedToolsCurrent(specs []config.DelegatedToolSpec, records []state.DelegatedTool) bool {
	if len(specs) != len(records) {
		return false
	}
	if len(specs) == 0 {
		return true
	}
	byExecutable := map[string]state.DelegatedTool{}
	for _, record := range records {
		byExecutable[record.Executable] = record
	}
	for _, spec := range specs {
		record, ok := byExecutable[spec.Executable]
		if !ok {
			return false
		}
		if !record.Installed {
			return false
		}
		if record.Manager != spec.Manager || record.Package != spec.Package || record.Python != spec.Python {
			return false
		}
		path, ok := externalToolPath(spec.Executable)
		if !ok {
			return false
		}
		if record.Path != "" && path != record.Path {
			return false
		}
	}
	return true
}

func delegatedProjectVersion(repoDir, fallback string) string {
	body, err := os.ReadFile(repoDir + "/pyproject.toml")
	if err != nil {
		return fallback
	}
	inProject := false
	for _, raw := range strings.Split(string(body), "\n") {
		line := strings.TrimSpace(raw)
		if line == "[project]" {
			inProject = true
			continue
		}
		if strings.HasPrefix(line, "[") {
			inProject = false
		}
		if !inProject || !strings.HasPrefix(line, "version") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		value := strings.Trim(strings.TrimSpace(parts[1]), `"'`)
		if value != "" {
			return value
		}
	}
	return fallback
}
