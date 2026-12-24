package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/adapters/approvalbroker"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/adapters/filesystem"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/adapters/sqlite"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/application"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/cli"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/mcpserver"
	"github.com/westng/ocean-watch/runtime/ocean-watch-go/internal/runtimeupdate"
)

var (
	gitCommit      = "UNSET"
	runtimeVersion = "UNSET"
)

func main() {
	_ = gitCommit
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) > 1 && os.Args[1] == "internal-approval-broker" {
		if len(os.Args) != 2 || approvalbroker.RunHelper(ctx, os.Stdin) != nil {
			// Never print a challenge, review document, or untrusted child error.
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "runtime" {
		os.Exit(runRuntimeCommand(ctx, os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		if len(os.Args) == 6 && os.Args[2] == "proxy" && os.Args[3] == "--stdio" && os.Args[4] == "--plugin-root" {
			if err := mcpserver.RunProxy(ctx, effectiveRuntimeVersion(), os.Args[5]); err != nil {
				fmt.Fprintln(os.Stderr, `{"timestamp":"","level":"error","status":"error","error_code":"MCP_PROXY_FAILED"}`)
				os.Exit(1)
			}
			return
		}
		if !mcpserver.IsServeCommand(os.Args[1:]) {
			fmt.Fprintln(os.Stderr, `{"timestamp":"","level":"error","status":"error","error_code":"INVALID_MCP_COMMAND"}`)
			os.Exit(2)
		}
		if os.Getenv(filesystem.ManagedRuntimeEnv) != "1" {
			pluginRoot, err := os.Getwd()
			if err != nil {
				fmt.Fprintln(os.Stderr, `{"timestamp":"","level":"error","status":"error","error_code":"MCP_PROXY_FAILED"}`)
				os.Exit(1)
			}
			if err := mcpserver.RunProxy(ctx, effectiveRuntimeVersion(), pluginRoot); err != nil {
				fmt.Fprintln(os.Stderr, `{"timestamp":"","level":"error","status":"error","error_code":"MCP_PROXY_FAILED"}`)
				os.Exit(1)
			}
			return
		}
		if err := mcpserver.RunManaged(ctx, effectiveRuntimeVersion()); err != nil {
			fmt.Fprintln(os.Stderr, `{"timestamp":"","level":"error","status":"error","error_code":"MCP_SERVER_FAILED"}`)
			os.Exit(1)
		}
		return
	}
	userHome, _ := os.UserHomeDir()
	executable, _ := os.Executable()
	binDir := filepath.Dir(executable)
	pluginRoot := filesystem.ResolvePluginRoot(binDir)
	// A damaged distribution may be missing the plugin.json used for discovery.
	if isSetupDoctor(os.Args[1:]) && filepath.Base(binDir) == "bin" && filepath.Base(filepath.Dir(binDir)) == ".codex-plugin" {
		pluginRoot = filepath.Dir(filepath.Dir(binDir))
	}
	runner := newCLIRunner(pluginRoot, userHome)
	os.Exit(runner.Execute(ctx, os.Args[1:]))
}

func isSetupDoctor(args []string) bool {
	return len(args) >= 2 && args[0] == "setup" && args[1] == "doctor"
}

func newCLIRunner(pluginRoot, userHome string) cli.Runner {
	return cli.Runner{
		PluginRoot:     pluginRoot,
		Routes:         application.DefaultRouteManifest(),
		RuntimeVersion: effectiveRuntimeVersion(),
		StateInspector: sqlite.Inspector{Path: filepath.Join(filesystem.StateHome(os.Getenv, userHome), "ads-plan-monitor", "state", "ocean-watch.db")},
	}
}

func effectiveRuntimeVersion() string {
	if runtimeVersion == "" || runtimeVersion == "UNSET" {
		return cli.Version
	}
	return runtimeVersion
}

func runRuntimeCommand(ctx context.Context, arguments []string) int {
	pluginRoot := ""
	filtered := make([]string, 0, len(arguments))
	for index := 0; index < len(arguments); index++ {
		if arguments[index] == "--" {
			filtered = append(filtered, arguments[index:]...)
			break
		}
		if arguments[index] == "--plugin-root" {
			if index+1 >= len(arguments) {
				fmt.Fprintln(os.Stderr, "runtime --plugin-root requires a path")
				return 2
			}
			pluginRoot = arguments[index+1]
			index++
			continue
		}
		filtered = append(filtered, arguments[index])
	}
	arguments = filtered
	userHome, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	manager := runtimeupdate.NewManager(filesystem.CodexHome(os.Getenv, userHome), pluginRoot)
	if len(arguments) == 0 {
		fmt.Fprintln(os.Stderr, "runtime command requires resolve, status, or exec")
		return 2
	}
	switch arguments[0] {
	case "resolve":
		if len(arguments) != 1 {
			fmt.Fprintln(os.Stderr, "runtime resolve accepts no arguments")
			return 2
		}
		candidate, resolveErr := manager.Resolve(ctx)
		if resolveErr != nil {
			fmt.Fprintln(os.Stderr, resolveErr)
			return 1
		}
		fmt.Fprintln(os.Stdout, candidate.BinaryPath)
	case "status":
		if len(arguments) != 1 {
			fmt.Fprintln(os.Stderr, "runtime status accepts no arguments")
			return 2
		}
		state, statusErr := manager.Status()
		if statusErr != nil {
			fmt.Fprintln(os.Stderr, statusErr)
			return 1
		}
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(state); err != nil {
			return 1
		}
	case "exec":
		if len(arguments) < 2 || arguments[1] != "--" {
			fmt.Fprintln(os.Stderr, "runtime exec requires -- before the child arguments")
			return 2
		}
		// Inspect the launcher's own bundle before selection can mask a missing file
		// with a cached copy or prevent the diagnostic command from starting.
		if manager.PluginRoot != "" && isSetupDoctor(arguments[2:]) {
			runner := newCLIRunner(manager.PluginRoot, userHome)
			runner.Getenv = func(key string) string {
				if key == filesystem.ManagedRuntimeEnv {
					return "1"
				}
				return os.Getenv(key)
			}
			return runner.Execute(ctx, arguments[2:])
		}
		candidate, lease, resolveErr := manager.ResolveLeased(ctx)
		if resolveErr != nil {
			fmt.Fprintln(os.Stderr, resolveErr)
			return 1
		}
		defer lease.Release()
		command := exec.CommandContext(ctx, candidate.BinaryPath, arguments[2:]...)
		command.Env = runtimeChildEnvironment(os.Environ())
		command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := command.Run(); err != nil {
			var exitError *exec.ExitError
			if errors.As(err, &exitError) {
				return exitError.ExitCode()
			}
			if ctx.Err() != nil {
				return 130
			}
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	default:
		fmt.Fprintln(os.Stderr, "unknown runtime command")
		return 2
	}
	return 0
}

func runtimeChildEnvironment(values []string) []string {
	prefix := filesystem.ManagedRuntimeEnv + "="
	result := make([]string, 0, len(values)+1)
	for _, value := range values {
		if !strings.HasPrefix(value, prefix) {
			result = append(result, value)
		}
	}
	return append(result, prefix+"1")
}
