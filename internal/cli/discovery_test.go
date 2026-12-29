package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/severity1/claude-agent-sdk-go/internal/shared"
)

// TestCLIDiscovery tests CLI binary discovery functionality
func TestCLIDiscovery(t *testing.T) {
	tests := []struct {
		name          string
		setupEnv      func(t *testing.T) (cleanup func())
		expectError   bool
		errorContains string
	}{
		{
			name:          "cli_not_found_error",
			setupEnv:      setupIsolatedEnvironment,
			expectError:   true,
			errorContains: "install",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cleanup := test.setupEnv(t)
			defer cleanup()

			_, err := FindCLI()
			assertCLIDiscoveryError(t, err, test.expectError, test.errorContains)
		})
	}
}

// TestCommandBuilding tests CLI command construction with various options.
// Streaming mode is unconditional, so commands always carry
// --input-format stream-json and never --print.
func TestCommandBuilding(t *testing.T) {
	tests := []struct {
		name     string
		cliPath  string
		options  *shared.Options
		validate func(*testing.T, []string)
	}{
		{
			name:     "basic_streaming_command",
			cliPath:  "/usr/local/bin/claude",
			options:  &shared.Options{},
			validate: validateStreamingCommand,
		},
		{
			name:     "nil_options_streaming_command",
			cliPath:  "/usr/local/bin/claude",
			options:  nil,
			validate: validateStreamingCommand,
		},
		{
			name:     "all_options_command",
			cliPath:  "/usr/local/bin/claude",
			options:  createFullOptionsSet(),
			validate: validateFullOptionsCommand,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := BuildCommand(test.cliPath, test.options)
			test.validate(t, cmd)
		})
	}
}

// TestBuildCommandAlwaysUsesStreamJSON pins that every constructed command
// uses --input-format stream-json and never --print.
func TestBuildCommandAlwaysUsesStreamJSON(t *testing.T) {
	tests := []struct {
		name    string
		options *shared.Options
	}{
		{"nil_options", nil},
		{"empty_options", &shared.Options{}},
		{"with_model", &shared.Options{Model: stringPtr("claude-sonnet-4-5")}},
		{"with_extra_args", &shared.Options{ExtraArgs: map[string]*string{"debug": nil}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := BuildCommand("/usr/local/bin/claude", test.options)
			assertContainsArgs(t, cmd, "--input-format", "stream-json")
			assertNotContainsArg(t, cmd, "--print")
		})
	}
}

// TestBuildCommandNeverEmitsAgentsFlag pins that agents travel via the
// initialize control request, not the --agents CLI flag.
func TestBuildCommandNeverEmitsAgentsFlag(t *testing.T) {
	options := &shared.Options{
		Agents: map[string]shared.AgentDefinition{
			"reviewer": {
				Description: "Reviews code",
				Prompt:      "You are a code reviewer.",
				Tools:       []string{"Read", "Grep"},
				Model:       shared.AgentModelSonnet,
			},
			"tester": {
				Description: "Writes tests",
				Prompt:      "You are a test author.",
			},
		},
	}

	cmd := BuildCommand("/usr/local/bin/claude", options)

	assertNotContainsArg(t, cmd, "--agents")
}

// TestCwdNotAddedToCommand tests that WithCwd() doesn't add --cwd flag
func TestCwdNotAddedToCommand(t *testing.T) {
	cwd := "/workspace/test"
	options := &shared.Options{
		Cwd: &cwd,
	}

	cmd := BuildCommand("/usr/local/bin/claude", options)

	// Verify --cwd flag is NOT in the command
	assertNotContainsArg(t, cmd, "--cwd")

	// Verify the working directory path is also NOT in the command
	for _, arg := range cmd {
		if arg == cwd {
			t.Errorf("Expected command to not contain working directory path %s as argument, got %v", cwd, cmd)
		}
	}
}

// TestEffortFlagSupport tests that the Effort option maps to the --effort flag.
func TestEffortFlagSupport(t *testing.T) {
	effort := "high"
	options := &shared.Options{Effort: &effort}
	cmd := BuildCommand("/usr/local/bin/claude", options)
	assertContainsArgs(t, cmd, "--effort", "high")

	// When Effort is unset, no --effort flag should be emitted.
	cmd = BuildCommand("/usr/local/bin/claude", &shared.Options{})
	assertNotContainsArg(t, cmd, "--effort")
}

// TestThinkingFlagSupport tests the CLI flags for Thinking and MaxThinkingTokens.
func TestThinkingFlagSupport(t *testing.T) {
	tests := []struct {
		name     string
		options  *shared.Options
		want     [][2]string
		notWants []string
	}{
		{
			name:     "no thinking options emit no flags",
			options:  &shared.Options{},
			notWants: []string{"--thinking", "--max-thinking-tokens", "--thinking-display"},
		},
		{
			name:     "max thinking tokens",
			options:  &shared.Options{MaxThinkingTokens: 5000},
			want:     [][2]string{{"--max-thinking-tokens", "5000"}},
			notWants: []string{"--thinking"},
		},
		{
			name:     "adaptive",
			options:  &shared.Options{Thinking: shared.ThinkingConfigAdaptive{}},
			want:     [][2]string{{"--thinking", "adaptive"}},
			notWants: []string{"--max-thinking-tokens", "--thinking-display"},
		},
		{
			name:     "adaptive pointer",
			options:  &shared.Options{Thinking: &shared.ThinkingConfigAdaptive{}},
			want:     [][2]string{{"--thinking", "adaptive"}},
			notWants: []string{"--max-thinking-tokens"},
		},
		{
			name:     "enabled",
			options:  &shared.Options{Thinking: shared.ThinkingConfigEnabled{BudgetTokens: 2000}},
			want:     [][2]string{{"--max-thinking-tokens", "2000"}},
			notWants: []string{"--thinking", "--thinking-display"},
		},
		{
			name:     "disabled",
			options:  &shared.Options{Thinking: shared.ThinkingConfigDisabled{}},
			want:     [][2]string{{"--thinking", "disabled"}},
			notWants: []string{"--max-thinking-tokens", "--thinking-display"},
		},
		{
			name: "adaptive with display",
			options: &shared.Options{Thinking: shared.ThinkingConfigAdaptive{
				Display: shared.ThinkingDisplaySummarized,
			}},
			want: [][2]string{{"--thinking", "adaptive"}, {"--thinking-display", "summarized"}},
		},
		{
			name: "enabled with display",
			options: &shared.Options{Thinking: shared.ThinkingConfigEnabled{
				BudgetTokens: 2000,
				Display:      shared.ThinkingDisplayOmitted,
			}},
			want: [][2]string{{"--max-thinking-tokens", "2000"}, {"--thinking-display", "omitted"}},
		},
		{
			name: "thinking takes precedence over max thinking tokens",
			options: &shared.Options{
				MaxThinkingTokens: 9000,
				Thinking:          shared.ThinkingConfigEnabled{BudgetTokens: 2000},
			},
			want:     [][2]string{{"--max-thinking-tokens", "2000"}},
			notWants: []string{"9000"},
		},
		{
			name:     "typed nil adaptive is treated as unset",
			options:  &shared.Options{Thinking: (*shared.ThinkingConfigAdaptive)(nil), MaxThinkingTokens: 3000},
			want:     [][2]string{{"--max-thinking-tokens", "3000"}},
			notWants: []string{"--thinking"},
		},
		{
			name:     "typed nil enabled is treated as unset",
			options:  &shared.Options{Thinking: (*shared.ThinkingConfigEnabled)(nil)},
			notWants: []string{"--thinking", "--max-thinking-tokens"},
		},
		{
			name:     "typed nil disabled is treated as unset",
			options:  &shared.Options{Thinking: (*shared.ThinkingConfigDisabled)(nil)},
			notWants: []string{"--thinking", "--max-thinking-tokens"},
		},
		{
			name: "disabled takes precedence over max thinking tokens",
			options: &shared.Options{
				MaxThinkingTokens: 9000,
				Thinking:          shared.ThinkingConfigDisabled{},
			},
			want:     [][2]string{{"--thinking", "disabled"}},
			notWants: []string{"--max-thinking-tokens"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := BuildCommand("/usr/local/bin/claude", test.options)
			for _, pair := range test.want {
				assertContainsArgs(t, cmd, pair[0], pair[1])
			}
			for _, arg := range test.notWants {
				assertNotContainsArg(t, cmd, arg)
			}
		})
	}
}

// TestCLIDiscoveryLocations tests CLI discovery path generation
func TestCLIDiscoveryLocations(t *testing.T) {
	locations := getCommonCLILocations()

	assertDiscoveryLocations(t, locations)
	assertPlatformSpecificPaths(t, locations)
}

// TestNodeJSDependencyValidation tests Node.js validation
func TestNodeJSDependencyValidation(t *testing.T) {
	err := ValidateNodeJS()
	assertNodeJSValidation(t, err)
}

// TestExtraArgsSupport tests arbitrary CLI flag support
func TestExtraArgsSupport(t *testing.T) {
	tests := []struct {
		name      string
		extraArgs map[string]*string
		validate  func(*testing.T, []string)
	}{
		{
			name:      "boolean_flags",
			extraArgs: map[string]*string{"debug": nil, "trace": nil},
			validate:  validateBooleanExtraArgs,
		},
		{
			name:      "value_flags",
			extraArgs: map[string]*string{"log-level": &[]string{"info"}[0]},
			validate:  validateValueExtraArgs,
		},
		{
			name:      "dash_leading_value_uses_equals_form",
			extraArgs: map[string]*string{"debug": &[]string{"--version"}[0]},
			validate:  validateDashValueExtraArgs,
		},
		{
			name:      "single_dash_value_uses_equals_form",
			extraArgs: map[string]*string{"log-file": &[]string{"-"}[0]},
			validate:  validateSingleDashExtraArgs,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			options := &shared.Options{ExtraArgs: test.extraArgs}
			cmd := BuildCommand("/usr/local/bin/claude", options)
			test.validate(t, cmd)
		})
	}
}

// TestBetasFlagSupport tests SDK beta features CLI flag support
func TestBetasFlagSupport(t *testing.T) {
	tests := []struct {
		name     string
		betas    []shared.SdkBeta
		validate func(*testing.T, []string)
	}{
		{
			name:     "single_beta",
			betas:    []shared.SdkBeta{shared.SdkBetaContext1M},
			validate: validateSingleBetaFlag,
		},
		{
			name:     "multiple_betas",
			betas:    []shared.SdkBeta{shared.SdkBetaContext1M, "other-beta"},
			validate: validateMultipleBetasFlag,
		},
		{
			name:     "empty_betas",
			betas:    []shared.SdkBeta{},
			validate: validateNoBetasFlag,
		},
		{
			name:     "nil_betas",
			betas:    nil,
			validate: validateNoBetasFlag,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			options := &shared.Options{Betas: test.betas}
			cmd := BuildCommand("/usr/local/bin/claude", options)
			test.validate(t, cmd)
		})
	}
}

// TestWorkingDirectoryValidation tests working directory validation
func TestWorkingDirectoryValidation(t *testing.T) {
	tests := []struct {
		name          string
		setup         func(t *testing.T) string
		expectError   bool
		errorContains string
	}{
		{
			name:        "existing_directory",
			setup:       func(t *testing.T) string { return t.TempDir() },
			expectError: false,
		},
		{
			name:        "empty_path",
			setup:       func(_ *testing.T) string { return "" },
			expectError: false,
		},
		{
			name: "nonexistent_directory",
			setup: func(t *testing.T) string {
				return filepath.Join(t.TempDir(), "does-not-exist")
			},
			expectError: true,
		},
		{
			name: "file_not_directory",
			setup: func(t *testing.T) string {
				tempFile := filepath.Join(t.TempDir(), "testfile")
				if err := os.WriteFile(tempFile, []byte("test"), 0o600); err != nil {
					t.Fatalf("Failed to write test file: %v", err)
				}
				return tempFile
			},
			expectError:   true,
			errorContains: "not a directory",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := test.setup(t)
			err := ValidateWorkingDirectory(path)
			assertValidationError(t, err, test.expectError, test.errorContains)
		})
	}
}

// Helper Functions

func setupIsolatedEnvironment(t *testing.T) func() {
	t.Helper()
	tempHome := t.TempDir()
	originalHome := os.Getenv("HOME")
	originalPath := os.Getenv("PATH")

	if runtime.GOOS == windowsOS {
		originalHome = os.Getenv("USERPROFILE")
		_ = os.Setenv("USERPROFILE", tempHome)
	} else {
		_ = os.Setenv("HOME", tempHome)
	}
	_ = os.Setenv("PATH", "/nonexistent/path")

	return func() {
		if runtime.GOOS == windowsOS {
			_ = os.Setenv("USERPROFILE", originalHome)
		} else {
			_ = os.Setenv("HOME", originalHome)
		}
		_ = os.Setenv("PATH", originalPath)
	}
}

func createFullOptionsSet() *shared.Options {
	systemPrompt := "You are a helpful assistant"
	appendPrompt := "Additional context"
	model := "claude-3-sonnet"
	permissionMode := shared.PermissionModeAcceptEdits
	resume := "session123"
	settings := "/path/to/settings.json"
	cwd := "/workspace"
	testValue := "test"

	return &shared.Options{
		AllowedTools:         []string{"Read", "Write"},
		DisallowedTools:      []string{"Bash", "Delete"},
		SystemPrompt:         &systemPrompt,
		AppendSystemPrompt:   &appendPrompt,
		Model:                &model,
		MaxThinkingTokens:    10000,
		PermissionMode:       &permissionMode,
		ContinueConversation: true,
		Resume:               &resume,
		MaxTurns:             25,
		Settings:             &settings,
		Cwd:                  &cwd,
		AddDirs:              []string{"/extra/dir1", "/extra/dir2"},
		McpServers:           make(map[string]shared.McpServerConfig),
		ExtraArgs:            map[string]*string{"custom-flag": nil, "with-value": &testValue},
	}
}

// Assertion helpers

func assertCLIDiscoveryError(t *testing.T, err error, expectError bool, errorContains string) {
	t.Helper()
	if (err != nil) != expectError {
		t.Errorf("error = %v, expectError %v", err, expectError)
		return
	}
	if expectError && errorContains != "" && !strings.Contains(err.Error(), errorContains) {
		t.Errorf("error = %v, expected message to contain %q", err, errorContains)
	}
}

func assertDiscoveryLocations(t *testing.T, locations []string) {
	t.Helper()
	if len(locations) == 0 {
		t.Fatal("Expected at least one CLI location, got none")
	}
}

func assertPlatformSpecificPaths(t *testing.T, locations []string) {
	t.Helper()
	homeDir, err := os.UserHomeDir()
	if err != nil {
		homeDir = "."
	}
	expected := filepath.Join(homeDir, ".npm-global", "bin", "claude")
	if runtime.GOOS == windowsOS {
		expected = filepath.Join(homeDir, ".local", "bin", "claude.exe")
	}

	found := false
	for _, location := range locations {
		if location == expected {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("Expected location %s in discovery paths", expected)
	}
}

func assertNodeJSValidation(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		errMsg := err.Error()
		if !strings.Contains(errMsg, "Node.js") {
			t.Error("Error message should mention Node.js")
		}
		if !strings.Contains(errMsg, "https://nodejs.org") {
			t.Error("Error message should include Node.js download URL")
		}
	}
}

func assertValidationError(t *testing.T, err error, expectError bool, errorContains string) {
	t.Helper()
	if (err != nil) != expectError {
		t.Errorf("error = %v, expectError %v", err, expectError)
		return
	}
	if expectError && errorContains != "" && !strings.Contains(err.Error(), errorContains) {
		t.Errorf("error = %v, expected message to contain %q", err, errorContains)
	}
}

// Command validation helpers

func validateStreamingCommand(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArgs(t, cmd, "--output-format", "stream-json")
	assertContainsArg(t, cmd, "--verbose")
	assertContainsArgs(t, cmd, "--input-format", "stream-json")
	assertNotContainsArg(t, cmd, "--print")
}

func validateFullOptionsCommand(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArgs(t, cmd, "--allowed-tools", "Read,Write")
	assertContainsArgs(t, cmd, "--disallowed-tools", "Bash,Delete")
	assertContainsArgs(t, cmd, "--system-prompt", "You are a helpful assistant")
	assertContainsArgs(t, cmd, "--model", "claude-3-sonnet")
	assertContainsArg(t, cmd, "--continue")
	assertContainsArg(t, cmd, "--resume=session123")
	assertContainsArg(t, cmd, "--custom-flag")
	assertContainsArgs(t, cmd, "--with-value", "test")
}

func validateBooleanExtraArgs(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--debug")
	assertContainsArg(t, cmd, "--trace")
}

func validateValueExtraArgs(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArgs(t, cmd, "--log-level", "info")
}

func validateDashValueExtraArgs(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--debug=--version")
	assertNotContainsArg(t, cmd, "--version")
	assertNotContainsArg(t, cmd, "--debug")
}

func validateSingleDashExtraArgs(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--log-file=-")
	assertNotContainsArg(t, cmd, "-")
}

func validateSingleBetaFlag(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArgs(t, cmd, "--betas", "context-1m-2025-08-07")
}

func validateMultipleBetasFlag(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArgs(t, cmd, "--betas", "context-1m-2025-08-07,other-beta")
}

func validateNoBetasFlag(t *testing.T, cmd []string) {
	t.Helper()
	assertNotContainsArg(t, cmd, "--betas")
}

// Low-level assertion helpers

func assertContainsArg(t *testing.T, args []string, target string) {
	t.Helper()
	for _, arg := range args {
		if arg == target {
			return
		}
	}
	t.Errorf("Expected command to contain %s, got %v", target, args)
}

func assertNotContainsArg(t *testing.T, args []string, target string) {
	t.Helper()
	for _, arg := range args {
		if arg == target {
			t.Errorf("Expected command to not contain %s, got %v", target, args)
			return
		}
	}
}

func assertContainsArgs(t *testing.T, args []string, flag, value string) {
	t.Helper()
	for i, arg := range args {
		if arg == flag && i+1 < len(args) && args[i+1] == value {
			return
		}
	}
	t.Errorf("Expected command to contain %s %s, got %v", flag, value, args)
}

// TestFindCLISuccess tests successful CLI discovery paths
func TestFindCLISuccess(t *testing.T) {
	// Test when CLI is found in PATH
	t.Run("cli_found_in_path", func(t *testing.T) {
		// FindCLI only checks file existence + executability; it never
		// invokes the binary. A minimal executable placeholder is enough,
		// no shell-script body required.
		tempDir := t.TempDir()
		cliPath := filepath.Join(tempDir, "claude")
		if runtime.GOOS == windowsOS {
			cliPath += ".exe"
		}

		//nolint:gosec // G306: Test file needs execute permission for mock CLI binary.
		if err := os.WriteFile(cliPath, []byte{0}, 0o700); err != nil {
			t.Fatalf("Failed to create test CLI: %v", err)
		}

		// Temporarily modify PATH
		originalPath := os.Getenv("PATH")
		newPath := tempDir + string(os.PathListSeparator) + originalPath
		if err := os.Setenv("PATH", newPath); err != nil {
			t.Fatalf("Failed to set PATH: %v", err)
		}
		defer func() {
			if err := os.Setenv("PATH", originalPath); err != nil {
				t.Logf("Failed to restore PATH: %v", err)
			}
		}()

		found, err := FindCLI()
		if err != nil {
			t.Errorf("Expected CLI to be found, got error: %v", err)
		}
		if !strings.Contains(found, "claude") {
			t.Errorf("Expected found path to contain 'claude', got: %s", found)
		}
	})

	// Test executable validation on Unix
	if runtime.GOOS != windowsOS {
		t.Run("non_executable_file_skipped", func(t *testing.T) {
			// Create a non-executable file in a location that would be found
			tempDir := t.TempDir()
			cliPath := filepath.Join(tempDir, ".npm-global", "bin", "claude")
			if err := os.MkdirAll(filepath.Dir(cliPath), 0o750); err != nil {
				t.Fatalf("Failed to create directory: %v", err)
			}
			if err := os.WriteFile(cliPath, []byte("not executable"), 0o600); err != nil {
				t.Fatalf("Failed to write file: %v", err)
			}

			// Mock home directory
			originalHome := os.Getenv("HOME")
			if err := os.Setenv("HOME", tempDir); err != nil {
				t.Fatalf("Failed to set HOME: %v", err)
			}
			defer func() {
				if err := os.Setenv("HOME", originalHome); err != nil {
					t.Logf("Failed to restore HOME: %v", err)
				}
			}()

			// Isolate PATH to force common location search
			originalPath := os.Getenv("PATH")
			if err := os.Setenv("PATH", "/nonexistent"); err != nil {
				t.Fatalf("Failed to set PATH: %v", err)
			}
			defer func() {
				if err := os.Setenv("PATH", originalPath); err != nil {
					t.Logf("Failed to restore PATH: %v", err)
				}
			}()

			_, err := FindCLI()
			// Should fail because file is not executable
			if err == nil {
				t.Error("Expected error for non-executable file")
			}
		})
	}
}

// TestGetCommonCLILocationsPlatforms tests platform-specific path generation
func TestGetCommonCLILocationsPlatforms(t *testing.T) {
	// Test Windows paths
	if runtime.GOOS == windowsOS {
		t.Run("windows_paths", func(t *testing.T) {
			locations := getCommonCLILocations()
			for _, location := range locations {
				// Batch shims run through cmd.exe, so discovery offers only native executables (Python #1127).
				if !isWindowsNativeExe(location) {
					t.Errorf("Windows location %q is not a native executable", location)
				}
			}
		})
	}

	// Test home directory fallback
	t.Run("home_directory_fallback", func(t *testing.T) {
		// Temporarily unset home directory env vars
		var originalHome string
		var envVar string

		if runtime.GOOS == windowsOS {
			envVar = "USERPROFILE"
		} else {
			envVar = "HOME"
		}

		originalHome = os.Getenv(envVar)
		if err := os.Unsetenv(envVar); err != nil {
			t.Fatalf("Failed to unset %s: %v", envVar, err)
		}
		defer func() {
			if err := os.Setenv(envVar, originalHome); err != nil {
				t.Logf("Failed to restore %s: %v", envVar, err)
			}
		}()

		locations := getCommonCLILocations()
		// Should still return paths, using current directory as fallback
		if len(locations) == 0 {
			t.Error("Expected fallback paths when home directory unavailable")
		}
	})
}

// TestValidateNodeJSSuccess tests successful Node.js validation
func TestValidateNodeJSSuccess(t *testing.T) {
	// This test assumes Node.js is available in the test environment
	// If Node.js is not available, we'll create a mock
	err := ValidateNodeJS()
	if err != nil {
		// Node.js not found - test the error path
		assertNodeJSValidation(t, err)
	} else {
		// Node.js found - validation should succeed
		t.Log("Node.js validation succeeded")
	}
}

// TestAddPermissionFlagsComplete tests all permission flag combinations
func TestAddPermissionFlagsComplete(t *testing.T) {
	tests := []struct {
		name    string
		options *shared.Options
		expect  map[string]string // flag -> value pairs
	}{
		{
			name: "permission_mode_only",
			options: &shared.Options{
				PermissionMode: func() *shared.PermissionMode {
					mode := shared.PermissionModeAcceptEdits
					return &mode
				}(),
			},
			expect: map[string]string{
				"--permission-mode": "acceptEdits",
			},
		},
		{
			name: "permission_prompt_tool_only",
			options: &shared.Options{
				PermissionPromptToolName: stringPtr("custom-tool"),
			},
			expect: map[string]string{
				"--permission-prompt-tool": "custom-tool",
			},
		},
		{
			name: "both_permission_flags",
			options: &shared.Options{
				PermissionMode: func() *shared.PermissionMode {
					mode := shared.PermissionModeBypassPermissions
					return &mode
				}(),
				PermissionPromptToolName: stringPtr("security-tool"),
			},
			expect: map[string]string{
				"--permission-mode":        "bypassPermissions",
				"--permission-prompt-tool": "security-tool",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := BuildCommand("/usr/local/bin/claude", test.options)

			for flag, expectedValue := range test.expect {
				assertContainsArgs(t, cmd, flag, expectedValue)
			}
		})
	}
}

// TestWorkingDirectoryValidationStatError tests stat error handling
func TestWorkingDirectoryValidationStatError(t *testing.T) {
	// Test with a path that will cause os.Stat to return a non-IsNotExist error
	// This is platform-dependent and hard to trigger reliably, so we test what we can

	// Test permission denied scenario (where possible)
	if runtime.GOOS != windowsOS {
		t.Run("permission_denied_directory", func(t *testing.T) {
			// Create a directory and remove permissions
			tempDir := t.TempDir()
			restrictedDir := filepath.Join(tempDir, "restricted")
			if err := os.Mkdir(restrictedDir, 0o000); err != nil {
				t.Fatalf("Failed to create restricted directory: %v", err)
			}
			defer func() {
				if err := os.Chmod(restrictedDir, 0o600); err != nil {
					t.Logf("Failed to restore directory permissions: %v", err)
				}
			}()

			// Try to validate a subdirectory of the restricted directory
			testPath := filepath.Join(restrictedDir, "subdir")
			err := ValidateWorkingDirectory(testPath)

			// Should return an error (either not exist or permission denied)
			if err == nil {
				t.Error("Expected error for inaccessible directory")
			}
		})
	}
}

func stringPtr(s string) *string {
	return &s
}

// TestToolsFlagSupport tests --tools CLI flag generation for both list and preset
func TestToolsFlagSupport(t *testing.T) {
	tests := []struct {
		name     string
		options  *shared.Options
		validate func(*testing.T, []string)
	}{
		{
			name: "tools_list",
			options: &shared.Options{
				Tools: []string{"Read", "Write", "Edit"},
			},
			validate: validateToolsListFlag,
		},
		{
			name: "tools_preset",
			options: &shared.Options{
				Tools: shared.ToolsPreset{Type: "preset", Preset: "claude_code"},
			},
			validate: validateToolsPresetFlag,
		},
		{
			name: "tools_nil",
			options: &shared.Options{
				Tools: nil,
			},
			validate: validateNoToolsFlag,
		},
		{
			name: "tools_empty_list",
			options: &shared.Options{
				Tools: []string{},
			},
			validate: validateEmptyToolsFlag,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := BuildCommand("/usr/local/bin/claude", test.options)
			test.validate(t, cmd)
		})
	}
}

// validateToolsListFlag checks that --tools flag is present with comma-separated list
func validateToolsListFlag(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArgs(t, cmd, "--tools", "Read,Write,Edit")
}

// validateToolsPresetFlag checks that --tools flag contains JSON preset
func validateToolsPresetFlag(t *testing.T, cmd []string) {
	t.Helper()
	// Find the --tools flag and check its value contains the preset JSON
	for i, arg := range cmd {
		if arg == "--tools" && i+1 < len(cmd) {
			value := cmd[i+1]
			// Should contain type and preset fields
			if !strings.Contains(value, `"type":"preset"`) || !strings.Contains(value, `"preset":"claude_code"`) {
				t.Errorf("Expected --tools value to contain preset JSON, got %q", value)
			}
			return
		}
	}
	t.Error("Expected --tools flag to be present")
}

// validateNoToolsFlag checks that --tools flag is not present
func validateNoToolsFlag(t *testing.T, cmd []string) {
	t.Helper()
	assertNotContainsArg(t, cmd, "--tools")
}

// validateEmptyToolsFlag checks that --tools flag is present with empty string value
// This is important because --tools "" explicitly disables all tools,
// which is different from nil (use default tools).
func validateEmptyToolsFlag(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArgs(t, cmd, "--tools", "")
}

// TestSystemPromptFileFlagSupport ports Python test_build_command_with_system_prompt_file.
func TestSystemPromptFileFlagSupport(t *testing.T) {
	tests := []struct {
		name    string
		options *shared.Options
		want    []string
	}{
		{"file", &shared.Options{SystemPromptFile: stringPtr("/path/to/prompt.md")}, []string{"--system-prompt-file=/path/to/prompt.md"}},
		{"path_with_spaces", &shared.Options{SystemPromptFile: stringPtr("/my prompts/a b.md")}, []string{"--system-prompt-file=/my prompts/a b.md"}},
		{"dash_path_stays_bound_to_flag", &shared.Options{SystemPromptFile: stringPtr("--version")}, []string{"--system-prompt-file=--version"}},
		{
			"file_and_append",
			&shared.Options{SystemPromptFile: stringPtr("prompt.md"), AppendSystemPrompt: stringPtr("Be concise.")},
			[]string{"--system-prompt-file=prompt.md", "--append-system-prompt", "Be concise."},
		},
		{"prompt_string", &shared.Options{SystemPrompt: stringPtr("You are helpful")}, []string{"--system-prompt", "You are helpful"}},
		{"unset", &shared.Options{}, nil},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := addModelAndPromptFlags(nil, test.options)
			if !reflect.DeepEqual(got, test.want) {
				t.Errorf("prompt flags = %q, want %q", got, test.want)
			}
		})
	}
}

// TestSessionManagementFlagsSupport tests fork_session and setting_sources CLI flags
func TestSessionManagementFlagsSupport(t *testing.T) {
	tests := []struct {
		name     string
		options  *shared.Options
		validate func(*testing.T, []string)
	}{
		{
			name:     "fork_session_enabled",
			options:  &shared.Options{ForkSession: true, SettingSources: []shared.SettingSource{}},
			validate: validateForkSessionEnabled,
		},
		{
			name:     "fork_session_disabled",
			options:  &shared.Options{ForkSession: false, SettingSources: []shared.SettingSource{}},
			validate: validateForkSessionDisabled,
		},
		{
			name:     "setting_sources_single",
			options:  &shared.Options{SettingSources: []shared.SettingSource{shared.SettingSourceUser}},
			validate: validateSettingSourcesSingle,
		},
		{
			name:     "setting_sources_multiple",
			options:  &shared.Options{SettingSources: []shared.SettingSource{shared.SettingSourceUser, shared.SettingSourceProject}},
			validate: validateSettingSourcesMultiple,
		},
		{
			name:     "setting_sources_all",
			options:  &shared.Options{SettingSources: []shared.SettingSource{shared.SettingSourceUser, shared.SettingSourceProject, shared.SettingSourceLocal}},
			validate: validateSettingSourcesAll,
		},
		{
			name:     "setting_sources_nil",
			options:  &shared.Options{},
			validate: validateSettingSourcesNil,
		},
		{
			name:     "setting_sources_nil_from_new_options",
			options:  shared.NewOptions(),
			validate: validateSettingSourcesNil,
		},
		{
			name:     "setting_sources_empty",
			options:  &shared.Options{SettingSources: []shared.SettingSource{}},
			validate: validateSettingSourcesEmpty,
		},
		{
			name: "fork_session_with_resume",
			options: &shared.Options{
				Resume:         stringPtr("session-123"),
				ForkSession:    true,
				SettingSources: []shared.SettingSource{shared.SettingSourceUser},
			},
			validate: validateForkSessionWithResume,
		},
		{
			// Python test_build_command_resume_session_at_and_drops_turn (#1198).
			name: "resume_session_at_and_drops_turn",
			options: &shared.Options{
				Resume:          stringPtr("abc123"),
				ForkSession:     true,
				ResumeSessionAt: stringPtr(testResumeAtUUID),
				ResumeDropsTurn: stringPtr(testDropsTurnUUID),
			},
			validate: validateResumeSessionAtAndDropsTurn,
		},
		{
			name:     "resume_drops_turn_omitted_by_default",
			options:  &shared.Options{Resume: stringPtr("abc123"), ResumeSessionAt: stringPtr("x")},
			validate: validateResumeDropsTurnOmitted,
		},
		{
			// An empty declaration reaches the CLI, which rejects it, so the guard is never silently off.
			name:     "empty_resume_drops_turn_forwarded",
			options:  &shared.Options{Resume: stringPtr("abc123"), ResumeSessionAt: stringPtr("x"), ResumeDropsTurn: stringPtr("")},
			validate: validateEmptyResumeDropsTurn,
		},
		{
			name:     "empty_resume_session_at_omitted",
			options:  &shared.Options{Resume: stringPtr("abc123"), ResumeSessionAt: stringPtr("")},
			validate: validateResumeSessionAtOmitted,
		},
		{
			name:     "resume_value_starting_with_dash",
			options:  &shared.Options{Resume: stringPtr("--version")},
			validate: validateResumeDashValue,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := BuildCommand("/usr/local/bin/claude", test.options)
			test.validate(t, cmd)
		})
	}
}

func validateForkSessionEnabled(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--fork-session")
}

func validateForkSessionDisabled(t *testing.T, cmd []string) {
	t.Helper()
	assertNotContainsArg(t, cmd, "--fork-session")
}

func validateSettingSourcesSingle(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--setting-sources=user")
}

func validateSettingSourcesMultiple(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--setting-sources=user,project")
}

func validateSettingSourcesAll(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--setting-sources=user,project,local")
}

// An empty list must reach the CLI as one token so it means "no sources" (Python #822).
func validateSettingSourcesEmpty(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--setting-sources=")
	assertNotContainsArg(t, cmd, "--setting-sources")
}

// Nil keeps the CLI defaults, so no flag is sent (Python #822).
func validateSettingSourcesNil(t *testing.T, cmd []string) {
	t.Helper()
	assertNoSettingSourcesFlag(t, cmd)
}

func assertNoSettingSourcesFlag(t *testing.T, cmd []string) {
	t.Helper()
	assertNoArgWithPrefix(t, cmd, "--setting-sources")
}

func validateForkSessionWithResume(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--resume=session-123")
	assertContainsArg(t, cmd, "--fork-session")
	assertContainsArg(t, cmd, "--setting-sources=user")
}

const (
	testResumeAtUUID  = "0d78eb23-2d48-4741-b970-4ed0a3356cce"
	testDropsTurnUUID = "ce0a8011-2c8d-40f2-86e5-d6e1b0c041c0"
)

func validateResumeSessionAtAndDropsTurn(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--resume-session-at="+testResumeAtUUID)
	assertContainsArg(t, cmd, "--resume-drops-turn="+testDropsTurnUUID)
	assertNotContainsArg(t, cmd, "--resume-session-at")
	assertNotContainsArg(t, cmd, "--resume-drops-turn")
	assertNotContainsArg(t, cmd, testResumeAtUUID)
	assertNotContainsArg(t, cmd, testDropsTurnUUID)
}

func validateResumeDropsTurnOmitted(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--resume-session-at=x")
	assertNoArgWithPrefix(t, cmd, "--resume-drops-turn")
}

func validateEmptyResumeDropsTurn(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--resume-drops-turn=")
}

// Python sends --resume-session-at only for a truthy value.
func validateResumeSessionAtOmitted(t *testing.T, cmd []string) {
	t.Helper()
	assertNoArgWithPrefix(t, cmd, "--resume-session-at")
}

func assertNoArgWithPrefix(t *testing.T, cmd []string, prefix string) {
	t.Helper()
	for _, arg := range cmd {
		if strings.HasPrefix(arg, prefix) {
			t.Errorf("Expected no %s argument, got %q in %v", prefix, arg, cmd)
		}
	}
}

// A dash-leading resume value must stay bound to --resume, not parse as its own flag (Python #1123).
func validateResumeDashValue(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--resume=--version")
	assertNotContainsArg(t, cmd, "--resume")
	assertNotContainsArg(t, cmd, "--version")
}

// TestPluginsFlagSupport tests --plugin-dir CLI flag generation
func TestPluginsFlagSupport(t *testing.T) {
	tests := []struct {
		name     string
		options  *shared.Options
		validate func(*testing.T, []string)
	}{
		{
			name: "single_local_plugin",
			options: &shared.Options{
				Plugins: []shared.SdkPluginConfig{
					{Type: shared.SdkPluginTypeLocal, Path: "/path/to/plugin"},
				},
			},
			validate: validateSinglePluginFlag,
		},
		{
			name: "multiple_local_plugins",
			options: &shared.Options{
				Plugins: []shared.SdkPluginConfig{
					{Type: shared.SdkPluginTypeLocal, Path: "/plugin1"},
					{Type: shared.SdkPluginTypeLocal, Path: "/plugin2"},
					{Type: shared.SdkPluginTypeLocal, Path: "/plugin3"},
				},
			},
			validate: validateMultiplePluginFlags,
		},
		{
			name: "empty_plugins",
			options: &shared.Options{
				Plugins: []shared.SdkPluginConfig{},
			},
			validate: validateNoPluginFlag,
		},
		{
			name: "nil_plugins",
			options: &shared.Options{
				Plugins: nil,
			},
			validate: validateNoPluginFlag,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := BuildCommand("/usr/local/bin/claude", test.options)
			test.validate(t, cmd)
		})
	}
}

// TestSandboxFlagSupport tests --settings flag generation for sandbox configuration
func TestSandboxFlagSupport(t *testing.T) {
	tests := []struct {
		name     string
		options  *shared.Options
		validate func(*testing.T, []string)
	}{
		{
			name: "sandbox_enabled",
			options: &shared.Options{
				Sandbox: &shared.SandboxSettings{
					Enabled:                  true,
					AutoAllowBashIfSandboxed: true,
				},
				SettingSources: []shared.SettingSource{},
			},
			validate: validateSandboxEnabled,
		},
		{
			name: "sandbox_with_excluded_commands",
			options: &shared.Options{
				Sandbox: &shared.SandboxSettings{
					Enabled:          true,
					ExcludedCommands: []string{"docker", "git"},
				},
				SettingSources: []shared.SettingSource{},
			},
			validate: validateSandboxWithExcludedCommands,
		},
		{
			name: "sandbox_with_network_config",
			options: &shared.Options{
				Sandbox: &shared.SandboxSettings{
					Enabled: true,
					Network: &shared.SandboxNetworkConfig{
						AllowUnixSockets:  []string{"/var/run/docker.sock"},
						AllowLocalBinding: true,
					},
				},
				SettingSources: []shared.SettingSource{},
			},
			validate: validateSandboxWithNetwork,
		},
		{
			name: "sandbox_nil",
			options: &shared.Options{
				Sandbox:        nil,
				SettingSources: []shared.SettingSource{},
			},
			validate: validateNoSandboxSettings,
		},
		{
			name: "sandbox_with_ignore_violations",
			options: &shared.Options{
				Sandbox: &shared.SandboxSettings{
					Enabled: true,
					IgnoreViolations: &shared.SandboxIgnoreViolations{
						File:    []string{"/tmp/*"},
						Network: []string{"localhost"},
					},
				},
				SettingSources: []shared.SettingSource{},
			},
			validate: validateSandboxWithIgnoreViolations,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := BuildCommand("/usr/local/bin/claude", test.options)
			test.validate(t, cmd)
		})
	}
}

// TestPluginsWithOtherFlags tests plugins work alongside other CLI flags
func TestPluginsWithOtherFlags(t *testing.T) {
	options := &shared.Options{
		Plugins: []shared.SdkPluginConfig{
			{Type: shared.SdkPluginTypeLocal, Path: "/my/plugin"},
		},
		Betas:          []shared.SdkBeta{shared.SdkBetaContext1M},
		AllowedTools:   []string{"Read", "Write"},
		SettingSources: []shared.SettingSource{},
	}

	cmd := BuildCommand("/usr/local/bin/claude", options)

	// Verify plugin flag is present
	assertContainsArgs(t, cmd, "--plugin-dir", "/my/plugin")

	// Verify other flags are also present
	assertContainsArgs(t, cmd, "--betas", "context-1m-2025-08-07")
	assertContainsArgs(t, cmd, "--allowed-tools", "Read,Write")
}

// TestPluginsOrderPreserved tests that plugin order is preserved in CLI flags
func TestPluginsOrderPreserved(t *testing.T) {
	options := &shared.Options{
		Plugins: []shared.SdkPluginConfig{
			{Type: shared.SdkPluginTypeLocal, Path: "/first"},
			{Type: shared.SdkPluginTypeLocal, Path: "/second"},
			{Type: shared.SdkPluginTypeLocal, Path: "/third"},
		},
		SettingSources: []shared.SettingSource{},
	}

	cmd := BuildCommand("/usr/local/bin/claude", options)

	// Find all --plugin-dir flags and verify order
	var pluginPaths []string
	for i, arg := range cmd {
		if arg == "--plugin-dir" && i+1 < len(cmd) {
			pluginPaths = append(pluginPaths, cmd[i+1])
		}
	}

	expected := []string{"/first", "/second", "/third"}
	if len(pluginPaths) != len(expected) {
		t.Errorf("Expected %d plugin paths, got %d", len(expected), len(pluginPaths))
		return
	}
	for i, exp := range expected {
		if pluginPaths[i] != exp {
			t.Errorf("Expected plugin path[%d] = %q, got %q", i, exp, pluginPaths[i])
		}
	}
}

func validateSinglePluginFlag(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArgs(t, cmd, "--plugin-dir", "/path/to/plugin")
}

func validateMultiplePluginFlags(t *testing.T, cmd []string) {
	t.Helper()
	// Each plugin should generate a separate --plugin-dir flag
	assertContainsArgs(t, cmd, "--plugin-dir", "/plugin1")
	assertContainsArgs(t, cmd, "--plugin-dir", "/plugin2")
	assertContainsArgs(t, cmd, "--plugin-dir", "/plugin3")
}

func validateNoPluginFlag(t *testing.T, cmd []string) {
	t.Helper()
	assertNotContainsArg(t, cmd, "--plugin-dir")
}

const settingsFlag = "--settings"

// validateSandboxEnabled checks that --settings flag contains sandbox enabled config
func validateSandboxEnabled(t *testing.T, cmd []string) {
	t.Helper()
	// Find the --settings flag and check its value contains sandbox config
	for i, arg := range cmd {
		if arg == settingsFlag && i+1 < len(cmd) {
			value := cmd[i+1]
			// Should contain sandbox enabled fields
			if !strings.Contains(value, `"sandbox"`) {
				t.Errorf("Expected --settings value to contain sandbox config, got %q", value)
			}
			if !strings.Contains(value, `"enabled":true`) {
				t.Errorf("Expected --settings value to contain enabled:true, got %q", value)
			}
			return
		}
	}
	t.Error("Expected --settings flag to be present for sandbox configuration")
}

// validateSandboxWithExcludedCommands checks sandbox with excluded commands
func validateSandboxWithExcludedCommands(t *testing.T, cmd []string) {
	t.Helper()
	for i, arg := range cmd {
		if arg == settingsFlag && i+1 < len(cmd) {
			value := cmd[i+1]
			if !strings.Contains(value, `"excludedCommands"`) {
				t.Errorf("Expected --settings value to contain excludedCommands, got %q", value)
			}
			if !strings.Contains(value, `"docker"`) {
				t.Errorf("Expected --settings value to contain docker command, got %q", value)
			}
			return
		}
	}
	t.Error("Expected --settings flag to be present")
}

// validateSandboxWithNetwork checks sandbox with network configuration
func validateSandboxWithNetwork(t *testing.T, cmd []string) {
	t.Helper()
	for i, arg := range cmd {
		if arg == settingsFlag && i+1 < len(cmd) {
			value := cmd[i+1]
			if !strings.Contains(value, `"network"`) {
				t.Errorf("Expected --settings value to contain network config, got %q", value)
			}
			if !strings.Contains(value, `"allowLocalBinding":true`) {
				t.Errorf("Expected --settings value to contain allowLocalBinding:true, got %q", value)
			}
			return
		}
	}
	t.Error("Expected --settings flag to be present")
}

// validateNoSandboxSettings checks that no sandbox-related --settings is added
func validateNoSandboxSettings(t *testing.T, cmd []string) {
	t.Helper()
	// When sandbox is nil, we should not add a --settings flag for sandbox
	// (unless there's an existing Settings value)
	for i, arg := range cmd {
		if arg == settingsFlag && i+1 < len(cmd) {
			value := cmd[i+1]
			if strings.Contains(value, `"sandbox"`) {
				t.Errorf("Expected no sandbox in --settings when Sandbox is nil, got %q", value)
			}
		}
	}
}

// validateSandboxWithIgnoreViolations checks sandbox with ignore violations
func validateSandboxWithIgnoreViolations(t *testing.T, cmd []string) {
	t.Helper()
	for i, arg := range cmd {
		if arg == settingsFlag && i+1 < len(cmd) {
			value := cmd[i+1]
			if !strings.Contains(value, `"ignoreViolations"`) {
				t.Errorf("Expected --settings value to contain ignoreViolations, got %q", value)
			}
			return
		}
	}
	t.Error("Expected --settings flag to be present")
}

// TestSandboxWithExistingSettings tests sandbox merging with existing settings
func TestSandboxWithExistingSettings(t *testing.T) {
	existingSettings := `{"model":"claude-3-sonnet"}`
	options := &shared.Options{
		Settings: &existingSettings,
		Sandbox: &shared.SandboxSettings{
			Enabled: true,
		},
		SettingSources: []shared.SettingSource{},
	}

	cmd := BuildCommand("/usr/local/bin/claude", options)

	// Count --settings flags - must be exactly 1
	settingsCount := 0
	var settingsValue string
	for i, arg := range cmd {
		if arg == settingsFlag && i+1 < len(cmd) {
			settingsCount++
			settingsValue = cmd[i+1]
		}
	}

	if settingsCount != 1 {
		t.Errorf("Expected exactly 1 --settings flag, got %d", settingsCount)
	}

	// MUST contain BOTH sandbox AND model in merged JSON
	if !strings.Contains(settingsValue, `"sandbox"`) {
		t.Errorf("Expected --settings to contain 'sandbox', got %q", settingsValue)
	}
	if !strings.Contains(settingsValue, `"model"`) {
		t.Errorf("Expected --settings to contain 'model', got %q", settingsValue)
	}
	if !strings.Contains(settingsValue, `"enabled":true`) {
		t.Errorf("Expected --settings to contain sandbox enabled:true, got %q", settingsValue)
	}
}

// TestOutputFormatFlagSupport tests --json-schema CLI flag generation for structured output
func TestOutputFormatFlagSupport(t *testing.T) {
	tests := []struct {
		name     string
		options  *shared.Options
		validate func(*testing.T, []string)
	}{
		{
			name: "json_schema_flag_present",
			options: &shared.Options{
				OutputFormat: &shared.OutputFormat{
					Type: "json_schema",
					Schema: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"answer": map[string]any{"type": "string"},
						},
					},
				},
			},
			validate: validateJSONSchemaFlagPresent,
		},
		{
			name: "no_flag_when_nil",
			options: &shared.Options{
				OutputFormat: nil,
			},
			validate: validateNoJSONSchemaFlag,
		},
		{
			name: "no_flag_when_nil_schema",
			options: &shared.Options{
				OutputFormat: &shared.OutputFormat{
					Type:   "json_schema",
					Schema: nil,
				},
			},
			validate: validateNoJSONSchemaFlag,
		},
		{
			name: "complex_nested_schema",
			options: &shared.Options{
				OutputFormat: &shared.OutputFormat{
					Type: "json_schema",
					Schema: map[string]any{
						"type": "object",
						"properties": map[string]any{
							"items": map[string]any{
								"type": "array",
								"items": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"name":  map[string]any{"type": "string"},
										"value": map[string]any{"type": "number"},
									},
								},
							},
						},
						"required": []string{"items"},
					},
				},
			},
			validate: validateJSONSchemaFlagPresent,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := BuildCommand("/usr/local/bin/claude", test.options)
			test.validate(t, cmd)
		})
	}
}

// TestOutputFormatFlagWithOtherOptions tests --json-schema flag works with other options
func TestOutputFormatFlagWithOtherOptions(t *testing.T) {
	systemPrompt := "You are helpful"
	permissionMode := shared.PermissionModeAcceptEdits

	options := &shared.Options{
		SystemPrompt:   &systemPrompt,
		PermissionMode: &permissionMode,
		OutputFormat: &shared.OutputFormat{
			Type: "json_schema",
			Schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"result": map[string]any{"type": "string"},
				},
			},
		},
	}

	cmd := BuildCommand("/usr/local/bin/claude", options)

	// Verify all flags are present
	assertContainsArgs(t, cmd, "--system-prompt", "You are helpful")
	assertContainsArgs(t, cmd, "--permission-mode", "acceptEdits")
	validateJSONSchemaFlagPresent(t, cmd)
}

// validateJSONSchemaFlagPresent checks that --json-schema flag is present with valid JSON
func validateJSONSchemaFlagPresent(t *testing.T, cmd []string) {
	t.Helper()
	for i, arg := range cmd {
		if arg == "--json-schema" && i+1 < len(cmd) {
			// Verify it's valid JSON
			var schema map[string]any
			if err := json.Unmarshal([]byte(cmd[i+1]), &schema); err != nil {
				t.Errorf("Expected valid JSON for --json-schema, got error: %v", err)
			}
			return
		}
	}
	t.Error("Expected --json-schema flag to be present")
}

// validateNoJSONSchemaFlag checks that --json-schema flag is not present
func validateNoJSONSchemaFlag(t *testing.T, cmd []string) {
	t.Helper()
	assertNotContainsArg(t, cmd, "--json-schema")
}

// TestIncludePartialMessagesFlagSupport tests CLI flag for partial message streaming
func TestIncludePartialMessagesFlagSupport(t *testing.T) {
	tests := []struct {
		name     string
		options  *shared.Options
		validate func(*testing.T, []string)
	}{
		{
			name: "flag_added_when_true",
			options: &shared.Options{
				IncludePartialMessages: true,
			},
			validate: func(t *testing.T, cmd []string) {
				t.Helper()
				assertContainsArg(t, cmd, "--include-partial-messages")
			},
		},
		{
			name: "flag_not_added_when_false",
			options: &shared.Options{
				IncludePartialMessages: false,
			},
			validate: func(t *testing.T, cmd []string) {
				t.Helper()
				assertNotContainsArg(t, cmd, "--include-partial-messages")
			},
		},
		{
			name:    "flag_not_added_by_default",
			options: &shared.Options{},
			validate: func(t *testing.T, cmd []string) {
				t.Helper()
				assertNotContainsArg(t, cmd, "--include-partial-messages")
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := BuildCommand("/usr/local/bin/claude", test.options)
			test.validate(t, cmd)
		})
	}
}

// TestIncludePartialMessagesWithOtherOptions tests flag interaction with other options
func TestIncludePartialMessagesWithOtherOptions(t *testing.T) {
	options := &shared.Options{
		IncludePartialMessages: true,
		MaxTurns:               5,
		ContinueConversation:   true,
	}

	cmd := BuildCommand("/usr/local/bin/claude", options)

	// Verify all flags are present
	assertContainsArg(t, cmd, "--include-partial-messages")
	assertContainsArgs(t, cmd, "--max-turns", "5")
	assertContainsArg(t, cmd, "--continue")
}

// TestCompareVersionParts tests semantic version comparison (mimics Python SDK list comparison)
func TestCompareVersionParts(t *testing.T) {
	tests := []struct {
		v1, v2 string
		want   int
	}{
		{"2.0.76", "2.0.76", 0},
		{"1.0.0", "2.0.76", -1},
		{"2.0.75", "2.0.76", -1},
		{"2.0.77", "2.0.76", 1},
		{"3.0.0", "2.0.76", 1},
		{"2.1.0", "2.0.76", 1},
	}
	for _, tt := range tests {
		t.Run(tt.v1+"_vs_"+tt.v2, func(t *testing.T) {
			if got := compareVersionParts(tt.v1, tt.v2); got != tt.want {
				t.Errorf("compareVersionParts(%q, %q) = %d, want %d", tt.v1, tt.v2, got, tt.want)
			}
		})
	}
}

// TestCheckCLIVersion tests CLI version check (mimics Python SDK _check_claude_version)
func TestCheckCLIVersion(t *testing.T) {
	ctx := context.Background()

	t.Run("outdated_returns_warning", func(t *testing.T) {
		mockCLI := createVersionMockCLI(t, "1.0.0")
		warning := CheckCLIVersion(ctx, mockCLI)
		if warning == "" {
			t.Error("Expected warning for outdated version")
		}
		if !strings.Contains(warning, "unsupported") {
			t.Error("Warning should mention 'unsupported'")
		}
	})

	t.Run("current_no_warning", func(t *testing.T) {
		mockCLI := createVersionMockCLI(t, MinimumCLIVersion)
		warning := CheckCLIVersion(ctx, mockCLI)
		if warning != "" {
			t.Errorf("Expected no warning, got: %s", warning)
		}
	})

	t.Run("newer_no_warning", func(t *testing.T) {
		mockCLI := createVersionMockCLI(t, "3.0.0")
		warning := CheckCLIVersion(ctx, mockCLI)
		if warning != "" {
			t.Errorf("Expected no warning, got: %s", warning)
		}
	})

	t.Run("invalid_path_silent", func(t *testing.T) {
		warning := CheckCLIVersion(ctx, "/nonexistent/claude")
		if warning != "" {
			t.Errorf("Expected silent failure, got: %s", warning)
		}
	})
}

// TestCheckCLIVersionSkipEnvVar tests CLAUDE_AGENT_SDK_SKIP_VERSION_CHECK env var
func TestCheckCLIVersionSkipEnvVar(t *testing.T) {
	ctx := context.Background()
	mockCLI := createVersionMockCLI(t, "1.0.0")

	t.Setenv("CLAUDE_AGENT_SDK_SKIP_VERSION_CHECK", "1")

	warning := CheckCLIVersion(ctx, mockCLI)
	if warning != "" {
		t.Errorf("Expected skip when env var set, got: %s", warning)
	}
}

// TestSkillsFlagSupport tests that the Skills option transforms AllowedTools
// and defaults SettingSources, matching the Python SDK's _apply_skills_defaults.
func TestSkillsFlagSupport(t *testing.T) {
	tests := []struct {
		name     string
		options  *shared.Options
		validate func(*testing.T, []string)
	}{
		{
			name:     "skills_all_adds_skill_tool",
			options:  &shared.Options{Skills: shared.SkillsAll},
			validate: validateSkillsAll,
		},
		{
			name: "skills_list_adds_scoped_skill_tools",
			options: &shared.Options{
				Skills: []string{"pdf", "docx"},
			},
			validate: validateSkillsList,
		},
		{
			name:     "skills_disabled_does_not_add_skill_tool",
			options:  &shared.Options{Skills: []string{}},
			validate: validateSkillsDisabled,
		},
		{
			name: "skills_defaults_setting_sources_to_user_project",
			options: &shared.Options{
				Skills: shared.SkillsAll,
			},
			validate: validateSkillsDefaultsSettingSources,
		},
		{
			// P1(b): the NewOptions default must not hide the skills default.
			name:     "skills_disabled_from_new_options_defaults_setting_sources",
			options:  newOptionsWithSkills([]string{}),
			validate: validateSkillsDefaultsSettingSources,
		},
		{
			name: "skills_does_not_override_explicit_setting_sources",
			options: &shared.Options{
				Skills:         shared.SkillsAll,
				SettingSources: []shared.SettingSource{shared.SettingSourceLocal},
			},
			validate: validateSkillsPreservesSettingSources,
		},
		{
			name: "skills_all_does_not_duplicate_existing_skill_tool",
			options: &shared.Options{
				AllowedTools: []string{"Skill", "Read"},
				Skills:       shared.SkillsAll,
			},
			validate: validateSkillsNoDuplicate,
		},
		{
			name: "skills_preserves_existing_allowed_tools",
			options: &shared.Options{
				AllowedTools: []string{"Read", "Write"},
				Skills:       []string{"pdf"},
			},
			validate: validateSkillsPreservesAllowedTools,
		},
		{
			name:     "skills_nil_is_noop",
			options:  &shared.Options{AllowedTools: []string{"Read"}},
			validate: validateSkillsNoop,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cmd := BuildCommand("/usr/local/bin/claude", test.options)
			test.validate(t, cmd)
		})
	}
}

func newOptionsWithSkills(skills any) *shared.Options {
	options := shared.NewOptions()
	options.Skills = skills
	return options
}

func validateSkillsAll(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArgs(t, cmd, "--allowed-tools", "Skill")
}

func validateSkillsList(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArgs(t, cmd, "--allowed-tools", "Skill(pdf),Skill(docx)")
}

func validateSkillsDisabled(t *testing.T, cmd []string) {
	t.Helper()
	for i, arg := range cmd {
		if arg == "--allowed-tools" && i+1 < len(cmd) {
			if strings.Contains(cmd[i+1], "Skill") {
				t.Errorf("Expected no Skill tool in --allowed-tools, got %q", cmd[i+1])
			}
		}
	}
}

func validateSkillsDefaultsSettingSources(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--setting-sources=user,project")
}

func validateSkillsPreservesSettingSources(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArg(t, cmd, "--setting-sources=local")
}

func validateSkillsNoDuplicate(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArgs(t, cmd, "--allowed-tools", "Skill,Read")
}

func validateSkillsPreservesAllowedTools(t *testing.T, cmd []string) {
	t.Helper()
	assertContainsArgs(t, cmd, "--allowed-tools", "Read,Write,Skill(pdf)")
}

func validateSkillsNoop(t *testing.T, cmd []string) {
	t.Helper()
	// AllowedTools unchanged; SettingSources stays nil, so no flag.
	assertContainsArgs(t, cmd, "--allowed-tools", "Read")
	assertNoSettingSourcesFlag(t, cmd)
}

// TestIsWindowsBatchPath pins Python _is_windows_batch_cli: any path component, split on ":", trailing ". " trimmed.
func TestIsWindowsBatchPath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{`claude.cmd`, true},
		{`claude.bat`, true},
		{`CLAUDE.CMD`, true},
		{`C:\Users\x\AppData\Roaming\npm\claude.cmd`, true},
		{`C:/Users/x/AppData/Roaming/npm/claude.cmd`, true},
		{`claude.cmd.`, true},
		{`claude.cmd. . `, true},
		{`claude.cmd:stream`, true},
		{`claude:evil.cmd`, true},
		{`C:claude.cmd`, true},
		{`.cmd`, true},
		{`claude.bat\..\claude.exe`, true},
		{`claude.cmd\...\..`, true},
		{`C:\tools\claude.exe`, false},
		{`claude.exe`, false},
		{`/home/x/.local/bin/claude`, false},
		{`claude.cmdx`, false},
		{`C:\cmd\claude.exe`, false},
		{``, false},
	}
	for _, tt := range tests {
		if got := isWindowsBatchPath(tt.path); got != tt.want {
			t.Errorf("isWindowsBatchPath(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

// TestIsWindowsNativeExe pins Python _is_windows_native_exe: final component only.
func TestIsWindowsNativeExe(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{`C:\Users\x\.local\bin\claude.exe`, true},
		{`claude.EXE`, true},
		{`claude.com`, true},
		{`claude.exe. `, true},
		{`claude.exe.cmd`, false},
		{`C:\Users\x\AppData\Roaming\npm\claude.cmd`, false},
		{`claude`, false},
		{`C:\claude.exe\claude`, false},
	}
	for _, tt := range tests {
		if got := isWindowsNativeExe(tt.path); got != tt.want {
			t.Errorf("isWindowsNativeExe(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

func TestRejectWindowsBatchCLI(t *testing.T) {
	if err := RejectWindowsBatchCLI("linux", `claude.cmd`); err != nil {
		t.Errorf("linux: unexpected error %v", err)
	}
	if err := RejectWindowsBatchCLI("darwin", `C:\npm\claude.bat`); err != nil {
		t.Errorf("darwin: unexpected error %v", err)
	}
	if err := RejectWindowsBatchCLI(windowsOS, `C:\Users\x\.local\bin\claude.exe`); err != nil {
		t.Errorf("windows exe: unexpected error %v", err)
	}

	path := `C:\Users\x\AppData\Roaming\npm\claude.cmd`
	err := RejectWindowsBatchCLI(windowsOS, path)
	var connErr *shared.ConnectionError
	if !errors.As(err, &connErr) {
		t.Fatalf("windows cmd: error = %T %v, want *shared.ConnectionError", err, err)
	}
	for _, want := range []string{path, "cmd.exe", "irm https://claude.ai/install.ps1 | iex", "WithCLIPath"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

// TestFindOnPath covers the PATH step of FindCLI: on Windows prefer a native claude.exe over a shim.
func TestFindOnPath(t *testing.T) {
	const (
		shim = `C:\npm\claude.cmd`
		exe  = `C:\Users\x\.local\bin\claude.exe`
	)
	lookPath := func(hits map[string]string) func(string) (string, error) {
		return func(name string) (string, error) {
			if p, ok := hits[name]; ok {
				return p, nil
			}
			return "", exec.ErrNotFound
		}
	}
	tests := []struct {
		name           string
		goos           string
		hits           map[string]string
		wantUse        string
		wantLastResort string
	}{
		{"unix_hit", "linux", map[string]string{"claude": "/usr/bin/claude"}, "/usr/bin/claude", ""},
		{"unix_miss", "linux", map[string]string{}, "", ""},
		{"windows_native_hit", windowsOS, map[string]string{"claude": exe}, exe, ""},
		{"windows_shim_and_exe", windowsOS, map[string]string{"claude": shim, "claude.exe": exe}, exe, ""},
		{"windows_shim_only", windowsOS, map[string]string{"claude": shim}, "", shim},
		{"windows_exe_probe_is_shim", windowsOS, map[string]string{"claude": shim, "claude.exe": `C:\npm\claude.exe.cmd`}, "", shim},
		{"windows_miss", windowsOS, map[string]string{}, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			use, lastResort := findOnPath(tt.goos, lookPath(tt.hits))
			if use != tt.wantUse || lastResort != tt.wantLastResort {
				t.Errorf("findOnPath() = (%q, %q), want (%q, %q)", use, lastResort, tt.wantUse, tt.wantLastResort)
			}
		})
	}
}

func TestCommonCLILocationsWindowsNativeOnly(t *testing.T) {
	home := filepath.Join("home", "x")
	locations := commonCLILocations(windowsOS, home)
	want := []string{filepath.Join(home, ".local", "bin", "claude.exe")}
	if !reflect.DeepEqual(locations, want) {
		t.Errorf("windows locations = %v, want %v", locations, want)
	}
	for _, location := range commonCLILocations("linux", home) {
		if isWindowsBatchPath(location) {
			t.Errorf("linux location %q looks like a batch path", location)
		}
	}
}
