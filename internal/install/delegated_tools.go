package install

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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

func preflightDelegatedTools(name string, specs []config.DelegatedToolSpec) (map[string]string, error) {
	managers := make(map[string]string, len(specs))
	for _, spec := range specs {
		if _, ok := managers[spec.Manager]; ok {
			continue
		}
		path, err := lookPathDelegatedManager(spec.Manager)
		if err != nil {
			return nil, fmt.Errorf("delegated %s tools: %w", name, err)
		}
		managers[spec.Manager] = path
	}
	return managers, nil
}

type supersededToolSnapshot struct {
	executable   string
	path         string
	canonicalDir string
	resolvedPath string
	lstatInfo    os.FileInfo
	statInfo     os.FileInfo
	isSymlink    bool
	linkTarget   string
}

func snapshotSupersededTools(tools []state.DelegatedTool) []supersededToolSnapshot {
	if len(tools) == 0 {
		return nil
	}
	snapshots := make([]supersededToolSnapshot, 0, len(tools))
	for _, tool := range tools {
		p := tool.Path
		if p == "" {
			if found, ok := externalToolPath(tool.Executable); ok {
				p = found
			}
		}
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		snap := supersededToolSnapshot{
			executable:   tool.Executable,
			path:         clean,
			canonicalDir: canonicalEntryPath(clean),
		}
		if linfo, err := os.Lstat(clean); err == nil {
			snap.lstatInfo = linfo
			if linfo.Mode()&os.ModeSymlink != 0 {
				snap.isSymlink = true
				if target, err := os.Readlink(clean); err == nil {
					snap.linkTarget = target
				}
			}
		}
		if info, err := os.Stat(clean); err == nil {
			snap.statInfo = info
		}
		if resolved, err := filepath.EvalSymlinks(clean); err == nil {
			snap.resolvedPath = resolved
		}
		snapshots = append(snapshots, snap)
	}
	return snapshots
}

func canonicalEntryPath(path string) string {
	clean := filepath.Clean(path)
	if resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(clean)); err == nil {
		return filepath.Join(resolvedDir, filepath.Base(clean))
	}
	return clean
}

func isUnchangedSupersededCandidate(candPath string, snap supersededToolSnapshot) bool {
	if snap.lstatInfo == nil {
		return false
	}
	clean := filepath.Clean(candPath)
	if clean != snap.path && canonicalEntryPath(clean) != snap.canonicalDir {
		return false
	}
	linfo, err := os.Lstat(clean)
	if err != nil {
		return false
	}
	if !os.SameFile(snap.lstatInfo, linfo) || linfo.Mode() != snap.lstatInfo.Mode() {
		return false
	}
	if snap.isSymlink {
		target, err := os.Readlink(clean)
		if err != nil || target != snap.linkTarget {
			return false
		}
	} else {
		if linfo.Size() != snap.lstatInfo.Size() || !linfo.ModTime().Equal(snap.lstatInfo.ModTime()) {
			return false
		}
	}
	if snap.resolvedPath != "" {
		resolved, err := filepath.EvalSymlinks(clean)
		if err != nil || resolved != snap.resolvedPath {
			return false
		}
	}
	if snap.statInfo != nil {
		info, err := os.Stat(clean)
		if err != nil {
			return false
		}
		if !os.SameFile(snap.statInfo, info) ||
			info.Mode() != snap.statInfo.Mode() ||
			info.Size() != snap.statInfo.Size() ||
			!info.ModTime().Equal(snap.statInfo.ModTime()) {
			return false
		}
	}
	return true
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode()&0o111 != 0
}

func resolveInstalledToolPath(executable string, superseded []supersededToolSnapshot) (string, bool) {
	isSuperseded := func(cand string) bool {
		for _, snap := range superseded {
			if snap.executable == executable && isUnchangedSupersededCandidate(cand, snap) {
				return true
			}
		}
		return false
	}
	if strings.ContainsRune(executable, filepath.Separator) {
		if isExecutableFile(executable) && !isSuperseded(executable) {
			return executable, true
		}
		return "", false
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		cand := filepath.Join(dir, executable)
		if !isExecutableFile(cand) {
			continue
		}
		if isSuperseded(cand) {
			continue
		}
		return cand, true
	}
	return "", false
}

func installDelegatedTools(
	name string,
	specs []config.DelegatedToolSpec,
	checkout delegatedCheckout,
	managerPaths map[string]string,
	superseded []supersededToolSnapshot,
) ([]state.DelegatedTool, error) {
	if len(specs) == 0 {
		return nil, nil
	}

	records := make([]state.DelegatedTool, 0, len(specs))
	for _, spec := range specs {
		mgrPath := managerPaths[spec.Manager]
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
		path, ok := resolveInstalledToolPath(spec.Executable, superseded)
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

func supersededDelegatedTools(previous []state.DelegatedTool, specs []config.DelegatedToolSpec) []state.DelegatedTool {
	type toolKey struct {
		manager string
		pkg     string
	}
	normalize := func(manager, pkg, executable string) toolKey {
		if manager == "" {
			manager = "pipx"
		}
		if pkg == "" {
			pkg = executable
		}
		return toolKey{manager: manager, pkg: pkg}
	}
	keep := make(map[toolKey]bool, len(specs))
	for _, spec := range specs {
		keep[normalize(spec.Manager, spec.Package, spec.Executable)] = true
	}
	var superseded []state.DelegatedTool
	for _, tool := range previous {
		if !keep[normalize(tool.Manager, tool.Package, tool.Executable)] {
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
