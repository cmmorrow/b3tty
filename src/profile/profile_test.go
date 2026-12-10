package profile

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseCommands(t *testing.T) {
	assert := assert.New(t)

	tests := []struct {
		name     string
		commands []string
		expected [][]string
		hasError bool
	}{
		{
			name:     "Single command",
			commands: []string{"echo hello"},
			expected: [][]string{{"echo", "hello"}},
			hasError: false,
		},
		{
			name:     "Multiple commands",
			commands: []string{"echo hello", "ls -l"},
			expected: [][]string{{"echo", "hello"}, {"ls", "-l"}},
			hasError: false,
		},
		{
			name:     "Command with quotes",
			commands: []string{"echo \"hello world\""},
			expected: [][]string{{"echo", "hello world"}},
			hasError: false,
		},
		{
			name:     "Command with unclosed quotes",
			commands: []string{"echo \"hello world"},
			expected: nil,
			hasError: true,
		},
		{
			name:     "Empty command",
			commands: []string{""},
			expected: [][]string{{}},
			hasError: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &Profile{Commands: tt.commands}
			result, err := p.ParseCommands()

			if tt.hasError {
				assert.Error(err)
			} else {
				assert.NoError(err)
				assert.Equal(tt.expected, result)
			}
		})
	}
}

func TestApplyToCommand(t *testing.T) {
	// Setup
	homeDir, err := os.UserHomeDir()
	assert.NoError(t, err)

	testPath, err := exec.LookPath("test")
	assert.NoError(t, err)

	testCases := []struct {
		name     string
		profile  Profile
		cmd      *exec.Cmd
		expected *exec.Cmd
	}{
		{
			name: "Empty WorkingDirectory",
			profile: Profile{
				WorkingDirectory: "",
				Shell:            "",
			},
			cmd:      exec.Command("test"),
			expected: &exec.Cmd{Path: testPath, Dir: homeDir, Args: []string{"test"}},
		},
		{
			name: "$HOME WorkingDirectory",
			profile: Profile{
				WorkingDirectory: "$HOME",
				Shell:            "",
			},
			cmd:      exec.Command("test"),
			expected: &exec.Cmd{Path: testPath, Dir: homeDir, Args: []string{"test"}},
		},
		{
			name: "Custom WorkingDirectory",
			profile: Profile{
				WorkingDirectory: "/custom/dir",
				Shell:            "",
			},
			cmd:      exec.Command("test"),
			expected: &exec.Cmd{Path: testPath, Dir: "/custom/dir", Args: []string{"test"}},
		},
		{
			name: "WorkingDirectory with ~",
			profile: Profile{
				WorkingDirectory: "~/custom",
				Shell:            "",
			},
			cmd:      exec.Command("test"),
			expected: &exec.Cmd{Path: testPath, Dir: filepath.Join(homeDir, "custom"), Args: []string{"test"}},
		},
		{
			name: "Custom Shell",
			profile: Profile{
				WorkingDirectory: "",
				Shell:            "/bin/customsh",
			},
			cmd:      exec.Command("test", "-c", "echo"),
			expected: &exec.Cmd{Path: testPath, Args: []string{"test", "-c", "/bin/customsh"}, Dir: homeDir},
		},
		{
			name: "Shell with $SHELL",
			profile: Profile{
				WorkingDirectory: "",
				Shell:            "$SHELL",
			},
			cmd:      exec.Command("test", "-c", "echo"),
			expected: &exec.Cmd{Path: testPath, Args: []string{"test", "-c", "echo"}, Dir: homeDir},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := tc.profile.ApplyToCommand(tc.cmd)
			assert.NoError(t, err)
			assert.Equal(t, tc.expected.Dir, result.Dir)
			assert.Equal(t, tc.expected.Path, result.Path)
			assert.Equal(t, tc.expected.Args, result.Args)
		})
	}
}
