package src

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cmmorrow/b3tty/src/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// writeTempConfig writes content to a temporary YAML file and returns its path.
// The file is removed automatically when the test finishes.
func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	f, err := os.CreateTemp("", "b3tty-*.yaml")
	require.NoError(t, err)
	t.Cleanup(func() { os.Remove(f.Name()) })
	_, err = f.WriteString(content)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	return f.Name()
}

// loadConfigErr runs LoadConfig against a throwaway Config and returns only
// the error, which is all the structural/type validation cases below care about.
func loadConfigErr(t *testing.T, path string) error {
	t.Helper()
	var cfg Config
	_, err := LoadConfig(path, &cfg)
	return err
}

func TestLoadConfigValidation(t *testing.T) {
	t.Run("valid full config passes", func(t *testing.T) {
		path := writeTempConfig(t, `
server:
  tls: true
  cert-file: "/path/to/cert"
  key-file: "/path/to/key"
  no-auth: false
  no-browser: false
  port: 8443
terminal:
  font-family: "monospace"
  font-size: 14
  rows: 24
  columns: 80
theme: "my-theme"
themes:
  my-theme:
    foreground: "#dbdbdb"
    background: "#15191e"
    black: "#14181d"
    bright-black: "#404040"
    red: "#eb5a4b"
    bright-red: "#ee837b"
profiles:
  work:
    working-directory: "~/projects"
    title: "Work"
    shell: "/bin/zsh"
    commands:
      - "echo hello"
`)
		assert.NoError(t, loadConfigErr(t, path))
	})

	t.Run("empty config passes", func(t *testing.T) {
		path := writeTempConfig(t, "")
		assert.NoError(t, loadConfigErr(t, path))
	})

	t.Run("partial config with only terminal section passes", func(t *testing.T) {
		path := writeTempConfig(t, `
terminal:
  font-size: 16
  rows: 30
`)
		assert.NoError(t, loadConfigErr(t, path))
	})

	t.Run("partial config with only server section passes", func(t *testing.T) {
		path := writeTempConfig(t, `
server:
  no-auth: true
  port: 9000
`)
		assert.NoError(t, loadConfigErr(t, path))
	})

	t.Run("unknown top-level key is rejected", func(t *testing.T) {
		path := writeTempConfig(t, `
unknown-key: true
`)
		err := loadConfigErr(t, path)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "unknown-key")
	})

	t.Run("misspelled server key is rejected", func(t *testing.T) {
		path := writeTempConfig(t, `
server:
  tls-enabled: true
`)
		err := loadConfigErr(t, path)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "tls-enabled")
	})

	t.Run("misspelled terminal key is rejected", func(t *testing.T) {
		path := writeTempConfig(t, `
terminal:
  fontsize: 14
`)
		err := loadConfigErr(t, path)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "fontsize")
	})

	t.Run("misspelled theme color key is rejected", func(t *testing.T) {
		path := writeTempConfig(t, `
themes:
  my-theme:
    colour: "#ffffff"
`)
		err := loadConfigErr(t, path)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "colour")
	})

	t.Run("misspelled profile key is rejected", func(t *testing.T) {
		path := writeTempConfig(t, `
profiles:
  work:
    workingdirectory: "~/projects"
`)
		err := loadConfigErr(t, path)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "workingdirectory")
	})

	t.Run("wrong type for font-size is rejected", func(t *testing.T) {
		path := writeTempConfig(t, `
terminal:
  font-size: "big"
`)
		err := loadConfigErr(t, path)
		assert.Error(t, err)
	})

	t.Run("wrong type for tls bool is rejected", func(t *testing.T) {
		// yaml.v3 coerces strings/numbers to bool, but a mapping never coerces.
		path := writeTempConfig(t, `
server:
  tls:
    enabled: true
`)
		err := loadConfigErr(t, path)
		assert.Error(t, err)
	})

	t.Run("wrong type for rows is rejected", func(t *testing.T) {
		// yaml.v3 truncates floats to int, but a mapping never coerces to int.
		path := writeTempConfig(t, `
terminal:
  rows:
    count: 24
`)
		err := loadConfigErr(t, path)
		assert.Error(t, err)
	})

	t.Run("wrong type for commands is rejected", func(t *testing.T) {
		path := writeTempConfig(t, `
profiles:
  work:
    commands: "not-a-list"
`)
		err := loadConfigErr(t, path)
		assert.Error(t, err)
	})

	t.Run("error message includes the config file path", func(t *testing.T) {
		path := writeTempConfig(t, `
unknown-key: true
`)
		err := loadConfigErr(t, path)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), path)
	})

	t.Run("file not found returns error", func(t *testing.T) {
		err := loadConfigErr(t, "/nonexistent/path/b3tty.yaml")
		assert.Error(t, err)
	})
}

func TestLoadConfigDecoding(t *testing.T) {
	t.Run("file values overwrite the seeded values", func(t *testing.T) {
		path := writeTempConfig(t, `
server:
  port: 9000
  no-auth: true
terminal:
  rows: 30
`)
		cfg := Config{
			Server:   ServerConfig{SettingsServerConfig: SettingsServerConfig{Port: 8080, ShowMenubar: "hover"}},
			Terminal: TerminalClient{Rows: 24, Columns: 80, AutoResize: true},
		}
		_, err := LoadConfig(path, &cfg)
		require.NoError(t, err)

		assert.Equal(t, 9000, cfg.Server.Port)
		assert.True(t, cfg.Server.NoAuth)
		assert.Equal(t, 30, cfg.Terminal.Rows)
	})

	t.Run("seeded values survive keys the file omits", func(t *testing.T) {
		// This is what makes the CLI > config > default precedence in
		// cmd/root.go work without a per-field is-this-key-set lookup.
		path := writeTempConfig(t, `
server:
  port: 9000
`)
		cfg := Config{
			Server:   ServerConfig{SettingsServerConfig: SettingsServerConfig{Port: 8080, ShowMenubar: "hover"}},
			Terminal: TerminalClient{Rows: 24, Columns: 80, AutoResize: true, FontFamily: "monospace"},
		}
		_, err := LoadConfig(path, &cfg)
		require.NoError(t, err)

		assert.Equal(t, "hover", cfg.Server.ShowMenubar)
		assert.Equal(t, 24, cfg.Terminal.Rows)
		assert.Equal(t, 80, cfg.Terminal.Columns)
		assert.True(t, cfg.Terminal.AutoResize)
		assert.Equal(t, "monospace", cfg.Terminal.FontFamily)
	})

	t.Run("an explicit false in the file overrides a true seed", func(t *testing.T) {
		path := writeTempConfig(t, `
terminal:
  auto-resize: false
`)
		cfg := Config{Terminal: TerminalClient{AutoResize: true}}
		_, err := LoadConfig(path, &cfg)
		require.NoError(t, err)
		assert.False(t, cfg.Terminal.AutoResize)
	})

	t.Run("ligatures keeps its false seed unless the file turns it on", func(t *testing.T) {
		absent := writeTempConfig(t, "terminal:\n  font-size: 16\n")
		cfg := Config{Terminal: TerminalClient{Ligatures: DEFAULT_LIGATURES}}
		_, err := LoadConfig(absent, &cfg)
		require.NoError(t, err)
		assert.False(t, cfg.Terminal.Ligatures)

		on := writeTempConfig(t, "terminal:\n  ligatures: true\n")
		cfg = Config{Terminal: TerminalClient{Ligatures: DEFAULT_LIGATURES}}
		_, err = LoadConfig(on, &cfg)
		require.NoError(t, err)
		assert.True(t, cfg.Terminal.Ligatures)
	})

	t.Run("translucent-shades keeps its false seed unless the file turns it on", func(t *testing.T) {
		absent := writeTempConfig(t, "terminal:\n  font-size: 16\n")
		cfg := Config{Terminal: TerminalClient{TranslucentShades: DEFAULT_TRANSLUCENT_SHADES}}
		_, err := LoadConfig(absent, &cfg)
		require.NoError(t, err)
		assert.False(t, cfg.Terminal.TranslucentShades)

		on := writeTempConfig(t, "terminal:\n  translucent-shades: true\n")
		cfg = Config{Terminal: TerminalClient{TranslucentShades: DEFAULT_TRANSLUCENT_SHADES}}
		_, err = LoadConfig(on, &cfg)
		require.NoError(t, err)
		assert.True(t, cfg.Terminal.TranslucentShades)
	})

	t.Run("default-session keeps its auto seed unless the file sets it", func(t *testing.T) {
		absent := writeTempConfig(t, "terminal:\n  font-size: 16\n")
		cfg := Config{Terminal: TerminalClient{DefaultSession: DEFAULT_SESSION_MODE}}
		_, err := LoadConfig(absent, &cfg)
		require.NoError(t, err)
		assert.Equal(t, DefaultSessionMode(SESSION_MODE_AUTO), cfg.Terminal.DefaultSession)

		for value, want := range map[string]string{
			"quick":      SESSION_MODE_QUICK,
			"new":        SESSION_MODE_NEW,
			"auto":       SESSION_MODE_AUTO,
			"persistent": SESSION_MODE_NEW, // the undocumented alias
		} {
			on := writeTempConfig(t, "terminal:\n  default-session: "+value+"\n")
			cfg = Config{Terminal: TerminalClient{DefaultSession: DEFAULT_SESSION_MODE}}
			_, err = LoadConfig(on, &cfg)
			require.NoError(t, err, value)
			assert.Equal(t, DefaultSessionMode(want), cfg.Terminal.DefaultSession, value)
		}
	})

	t.Run("default-session other than quick, new or auto is rejected with its line", func(t *testing.T) {
		path := writeTempConfig(t, "terminal:\n  font-size: 16\n  default-session: forever\n")
		cfg := Config{Terminal: TerminalClient{DefaultSession: DEFAULT_SESSION_MODE}}
		_, err := LoadConfig(path, &cfg)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "line 3")
		assert.Contains(t, err.Error(), `default-session must be quick, new or auto, not "forever"`)

		wrongType := writeTempConfig(t, "terminal:\n  default-session: [quick]\n")
		_, err = LoadConfig(wrongType, &cfg)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "line 2")
	})

	t.Run("theme and profile name case is preserved", func(t *testing.T) {
		path := writeTempConfig(t, `
themes:
  MyTheme:
    foreground: "#dbdbdb"
profiles:
  WorkProfile:
    shell: "/bin/zsh"
`)
		var cfg Config
		_, err := LoadConfig(path, &cfg)
		require.NoError(t, err)

		assert.Contains(t, cfg.Themes, "MyTheme")
		assert.Equal(t, "#dbdbdb", cfg.Themes["MyTheme"].Foreground)
		assert.Contains(t, cfg.Profiles, "WorkProfile")
		assert.Equal(t, "/bin/zsh", cfg.Profiles["WorkProfile"].Shell)
	})

	t.Run("hyphenated theme keys map to struct fields", func(t *testing.T) {
		path := writeTempConfig(t, `
themes:
  my-theme:
    bright-red: "#ee837b"
    selection-background: "#404040"
`)
		var cfg Config
		_, err := LoadConfig(path, &cfg)
		require.NoError(t, err)

		assert.Equal(t, "#ee837b", cfg.Themes["my-theme"].BrightRed)
		assert.Equal(t, "#404040", cfg.Themes["my-theme"].SelectionBackground)
	})
}

func TestLoadConfigKeys(t *testing.T) {
	t.Run("records nested dotted key paths", func(t *testing.T) {
		path := writeTempConfig(t, `
server:
  port: 9000
terminal:
  rows: 30
`)
		var cfg Config
		keys, err := LoadConfig(path, &cfg)
		require.NoError(t, err)

		assert.True(t, keys.Has("server"))
		assert.True(t, keys.Has("server.port"))
		assert.True(t, keys.Has("terminal.rows"))
		assert.False(t, keys.Has("terminal.columns"))
		assert.False(t, keys.Has("server.no-auth"))
	})

	t.Run("distinguishes an explicit zero value from an absent key", func(t *testing.T) {
		path := writeTempConfig(t, `
server:
  no-auth: false
`)
		var cfg Config
		keys, err := LoadConfig(path, &cfg)
		require.NoError(t, err)

		assert.False(t, cfg.Server.NoAuth)
		assert.True(t, keys.Has("server.no-auth"))
	})

	t.Run("empty file yields an empty key set", func(t *testing.T) {
		path := writeTempConfig(t, "")
		var cfg Config
		keys, err := LoadConfig(path, &cfg)
		require.NoError(t, err)
		assert.False(t, keys.Has("terminal.rows"))
	})

	t.Run("zero value reports every key as absent", func(t *testing.T) {
		var keys ConfigKeys
		assert.False(t, keys.Has("terminal.rows"))
	})
}

// ---------------------------------------------------------------------------
// ActivateThemeInConfig
// ---------------------------------------------------------------------------

// setupUpdateThemeTest creates a temp HOME directory, points HOME at it, and
// returns a helper that reads the resulting conf.yaml back as a generic map,
// along with the explicit config file path to pass to ActivateThemeInConfig /
// SaveThemeToConfig.
func setupUpdateThemeTest(t *testing.T) (func() map[string]any, string) {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	configPath := tmpHome + "/.config/b3tty/conf.yaml"
	return func() map[string]any {
		t.Helper()
		data, err := os.ReadFile(configPath)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, yaml.Unmarshal(data, &out))
		return out
	}, configPath
}

// writeInitialConfig pre-populates the conf.yaml under the current HOME.
func writeInitialConfig(t *testing.T, content string) {
	t.Helper()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	dir := home + "/.config/b3tty"
	require.NoError(t, os.MkdirAll(dir, 0755))
	require.NoError(t, os.WriteFile(dir+"/conf.yaml", []byte(content), 0644))
}

func TestActivateThemeInConfig(t *testing.T) {
	menu := func(out map[string]any) []any {
		list, _ := out["available-themes"].([]any)
		return list
	}

	t.Run("creates config file when none exists", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		require.NoError(t, ActivateThemeInConfig(cfgPath, "dracula"))
		out := readConfig()
		assert.Equal(t, "dracula", out["theme"])
		assert.Equal(t, []any{"dracula"}, menu(out))
	})

	t.Run("never writes theme colors", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		require.NoError(t, ActivateThemeInConfig(cfgPath, "dracula"))
		assert.NotContains(t, readConfig(), "themes")
	})

	t.Run("appends to the menu once, keeping its order", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, `
available-themes:
  - zenburn-mine
  - dracula
themes:
  zenburn-mine:
    foreground: "#dcdccc"
`)
		require.NoError(t, ActivateThemeInConfig(cfgPath, "one-light"))
		require.NoError(t, ActivateThemeInConfig(cfgPath, "dracula"))
		out := readConfig()
		assert.Equal(t, "dracula", out["theme"])
		assert.Equal(t, []any{"zenburn-mine", "dracula", "one-light"}, menu(out))
	})

	t.Run("seeds a missing menu from the user themes before appending", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, `
theme: zebra
themes:
  zebra:
    foreground: "#ffffff"
  alpha:
    foreground: "#000000"
  b3tty-dark:
    foreground: "#f8f8f2"
`)
		require.NoError(t, ActivateThemeInConfig(cfgPath, "b3tty-light"))
		// b3tty-dark, an old copy of a built-in, stays in the menu as the built-in.
		assert.Equal(t, []any{"alpha", "b3tty-dark", "zebra", "b3tty-light"}, menu(readConfig()))
	})

	t.Run("an existing empty menu stays otherwise empty", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, `
available-themes: []
themes:
  mine:
    foreground: "#ffffff"
`)
		require.NoError(t, ActivateThemeInConfig(cfgPath, "dracula"))
		assert.Equal(t, []any{"dracula"}, menu(readConfig()))
	})

	t.Run("preserves existing settings and themes", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, `
server:
  no-auth: true
  port: 9000
theme: mine
themes:
  mine:
    foreground: "#dbdbdb"
`)
		require.NoError(t, ActivateThemeInConfig(cfgPath, "dracula"))
		out := readConfig()
		server := out["server"].(map[string]any)
		assert.Equal(t, true, server["no-auth"])
		assert.Equal(t, 9000, server["port"])
		palette := out["themes"].(map[string]any)["mine"].(map[string]any)
		assert.Equal(t, "#dbdbdb", palette["foreground"])
	})

	t.Run("output passes LoadConfig", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		require.NoError(t, ActivateThemeInConfig(cfgPath, "dracula"))
		_ = readConfig() // ensure file exists
		assert.NoError(t, loadConfigErr(t, cfgPath))
	})
}

// ---------------------------------------------------------------------------
// SaveThemeToConfig
// ---------------------------------------------------------------------------

func TestSaveThemeToConfig(t *testing.T) {
	intPtr := func(v int) *int { return &v }

	t.Run("creates config file when none exists", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		require.NoError(t, SaveThemeToConfig(cfgPath, "dracula", Theme{Foreground: "#f8f8f2"}))
		out := readConfig()
		assert.Equal(t, "dracula", out["theme"])
	})

	t.Run("sets the theme key at the top level", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		require.NoError(t, SaveThemeToConfig(cfgPath, "catppuccin-mocha", Theme{Foreground: "#cdd6f4"}))
		assert.Equal(t, "catppuccin-mocha", readConfig()["theme"])
	})

	t.Run("always overwrites existing theme colors", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, `
theme: dracula
themes:
  dracula:
    foreground: "#aaaaaa"
`)
		require.NoError(t, SaveThemeToConfig(cfgPath, "dracula", Theme{Foreground: "#ffffff"}))
		out := readConfig()
		palette := out["themes"].(map[string]any)["dracula"].(map[string]any)
		assert.Equal(t, "#ffffff", palette["foreground"])
	})

	t.Run("preserves other existing themes", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, `
theme: b3tty-dark
themes:
  b3tty-dark:
    foreground: "#dbdbdb"
`)
		require.NoError(t, SaveThemeToConfig(cfgPath, "dracula", Theme{Foreground: "#f8f8f2"}))
		out := readConfig()
		themes := out["themes"].(map[string]any)
		assert.Contains(t, themes, "b3tty-dark")
		assert.Contains(t, themes, "dracula")
	})

	t.Run("preserves non-theme config sections", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, `
server:
  no-auth: true
  port: 9000
`)
		require.NoError(t, SaveThemeToConfig(cfgPath, "dracula", Theme{Foreground: "#f8f8f2"}))
		out := readConfig()
		server := out["server"].(map[string]any)
		assert.Equal(t, true, server["no-auth"])
		assert.Equal(t, 9000, server["port"])
	})

	t.Run("silently drops invalid color strings", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		require.NoError(t, SaveThemeToConfig(cfgPath, "dracula", Theme{
			Foreground: "#f8f8f2",
			Background: "rgb(40,42,54)",
		}))
		palette := readConfig()["themes"].(map[string]any)["dracula"].(map[string]any)
		assert.Equal(t, "#f8f8f2", palette["foreground"])
		assert.NotContains(t, palette, "background")
	})

	t.Run("output passes LoadConfig", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		require.NoError(t, SaveThemeToConfig(cfgPath, "dracula", Theme{
			Foreground: "#f8f8f2",
			Background: "#282a36",
			Cursor:     "#f8f8f2",
			Red:        "#ff5555",
			BrightRed:  "#ff6e6e",
		}))
		_ = readConfig()
		assert.NoError(t, loadConfigErr(t, cfgPath))
	})

	t.Run("writes background-image and background-image-transparency", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		require.NoError(t, SaveThemeToConfig(cfgPath, "my-theme", Theme{
			Foreground:                  "#ffffff",
			BackgroundImage:             "~/pics/bg.png",
			BackgroundImageTransparency: intPtr(20),
		}))
		palette := readConfig()["themes"].(map[string]any)["my-theme"].(map[string]any)
		assert.Equal(t, "~/pics/bg.png", palette["background-image"], "the path is stored as given, not expanded")
		assert.Equal(t, 20, palette["background-image-transparency"])
	})

	t.Run("writes an explicit zero transparency", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		require.NoError(t, SaveThemeToConfig(cfgPath, "my-theme", Theme{BackgroundImageTransparency: intPtr(0)}))
		palette := readConfig()["themes"].(map[string]any)["my-theme"].(map[string]any)
		assert.Equal(t, 0, palette["background-image-transparency"])
	})

	t.Run("clears background-image and transparency when the theme no longer sets them", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, `
theme: my-theme
themes:
  my-theme:
    foreground: "#aaaaaa"
    background-image: "/home/user/bg.png"
    background-image-transparency: 30
`)
		require.NoError(t, SaveThemeToConfig(cfgPath, "my-theme", Theme{Foreground: "#ffffff"}))
		palette := readConfig()["themes"].(map[string]any)["my-theme"].(map[string]any)
		assert.Equal(t, "#ffffff", palette["foreground"])
		assert.NotContains(t, palette, "background-image")
		assert.NotContains(t, palette, "background-image-transparency")
	})

	t.Run("background image fields round-trip through LoadConfig", func(t *testing.T) {
		_, cfgPath := setupUpdateThemeTest(t)
		require.NoError(t, SaveThemeToConfig(cfgPath, "my-theme", Theme{
			BackgroundImage:             "/srv/bg.png",
			BackgroundImageTransparency: intPtr(0),
		}))
		var cfg Config
		_, err := LoadConfig(cfgPath, &cfg)
		require.NoError(t, err)
		loaded := cfg.Themes["my-theme"]
		assert.Equal(t, "/srv/bg.png", loaded.BackgroundImage)
		require.NotNil(t, loaded.BackgroundImageTransparency, "an explicit 0 must not decode as absent")
		assert.Equal(t, 0, *loaded.BackgroundImageTransparency)
	})

	t.Run("keeps the package block on disk, ignoring theme.Package", func(t *testing.T) {
		_, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, `
themes:
  mine:
    foreground: "#aaaaaa"
    package:
      id: 6c0e9d2a-41f7-4c3b-9a55-0b8e2f1d7a10
      repo: https://github.com/example/themes
      author: Chris
      description: Soft pastels.
      theme-version: "1.0"
`)
		stale := ThemePackageDetails{ID: "00000000-0000-4000-8000-000000000000"}
		require.NoError(t, SaveThemeToConfig(cfgPath, "mine", Theme{Foreground: "#ffffff", Package: &stale}))

		var cfg Config
		_, err := LoadConfig(cfgPath, &cfg)
		require.NoError(t, err, "a package block must load under KnownFields")
		loaded := cfg.Themes["mine"]
		assert.Equal(t, "#ffffff", loaded.Foreground)
		require.NotNil(t, loaded.Package)
		assert.Equal(t, "6c0e9d2a-41f7-4c3b-9a55-0b8e2f1d7a10", loaded.Package.ID)
		assert.Equal(t, "1.0", loaded.Package.ThemeVersion)
	})
}

func TestThemePackageDetailsInConfig(t *testing.T) {
	details := ThemePackageDetails{
		ID: "6c0e9d2a-41f7-4c3b-9a55-0b8e2f1d7a10",
		ThemeMetadata: ThemeMetadata{
			Repo: "https://github.com/example/themes", Author: "Chris", Description: "Soft pastels.", ThemeVersion: "1.0",
		},
	}

	t.Run("round-trips and leaves the rest of the entry alone", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, `
theme: mine
themes:
  mine:
    foreground: "#aaaaaa"
`)
		require.NoError(t, SaveThemePackageToConfig(cfgPath, "mine", details))

		got, err := ReadThemePackageDetails(cfgPath, "mine")
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, details, *got)

		out := readConfig()
		assert.Equal(t, "mine", out["theme"])
		entry := out["themes"].(map[string]any)["mine"].(map[string]any)
		assert.Equal(t, "#aaaaaa", entry["foreground"])
		assert.Equal(t, "1.0", entry["package"].(map[string]any)["theme-version"])
	})

	t.Run("reads nil for a theme never exported, an unknown theme, or no file", func(t *testing.T) {
		_, cfgPath := setupUpdateThemeTest(t)
		got, err := ReadThemePackageDetails(cfgPath, "mine")
		require.NoError(t, err)
		assert.Nil(t, got)

		writeInitialConfig(t, "themes:\n  mine:\n    foreground: \"#aaaaaa\"\n")
		got, err = ReadThemePackageDetails(cfgPath, "mine")
		require.NoError(t, err)
		assert.Nil(t, got)
		got, err = ReadThemePackageDetails(cfgPath, "other")
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("refuses to save details for a theme not in the file", func(t *testing.T) {
		_, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, "themes: {}\n")
		require.ErrorContains(t, SaveThemePackageToConfig(cfgPath, "mine", details), `theme "mine" not found`)
	})
}

// ---------------------------------------------------------------------------
// SaveProfileToConfig
// ---------------------------------------------------------------------------

func TestAddThemeToConfig(t *testing.T) {
	readConfig, cfgPath := setupUpdateThemeTest(t)
	writeInitialConfig(t, "theme: dracula\navailable-themes: [dracula]\n")

	require.NoError(t, AddThemeToConfig(cfgPath, "copy", Theme{Foreground: "#ffffff", BackgroundImage: "/bg.png"}))
	out := readConfig()
	assert.Equal(t, "dracula", out["theme"], "a copy is not activated")
	assert.Equal(t, []any{"dracula", "copy"}, out["available-themes"])
	entry := out["themes"].(map[string]any)["copy"].(map[string]any)
	assert.Equal(t, "#ffffff", entry["foreground"])
	assert.Equal(t, "/bg.png", entry["background-image"])

	require.ErrorContains(t, AddThemeToConfig(cfgPath, "copy", Theme{}), "already exists")
}

func TestDeleteThemeFromConfig(t *testing.T) {
	t.Run("removes the definition, menu entry, and keys naming it", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, `theme: mine
default-theme: mine
available-themes: [dracula, mine]
themes:
  mine:
    foreground: "#ffffff"
  other:
    foreground: "#000000"
`)
		require.NoError(t, DeleteThemeFromConfig(cfgPath, "mine"))
		out := readConfig()
		assert.NotContains(t, out, "theme")
		assert.NotContains(t, out, "default-theme")
		assert.Equal(t, []any{"dracula"}, out["available-themes"])
		assert.Equal(t, map[string]any{"other": map[string]any{"foreground": "#000000"}}, out["themes"])
	})

	t.Run("seeds the menu first in a config without available-themes", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, "themes:\n  b:\n    foreground: \"#fff\"\n  a:\n    foreground: \"#000\"\n")
		require.NoError(t, DeleteThemeFromConfig(cfgPath, "a"))
		assert.Equal(t, []any{"b"}, readConfig()["available-themes"])
	})

	t.Run("leaves keys naming other themes alone", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, "theme: dracula\ndefault-theme: b3tty-dark\navailable-themes: [dracula, midnight]\n")
		require.NoError(t, DeleteThemeFromConfig(cfgPath, "midnight"))
		out := readConfig()
		assert.Equal(t, "dracula", out["theme"])
		assert.Equal(t, "b3tty-dark", out["default-theme"])
		assert.Equal(t, []any{"dracula"}, out["available-themes"])
	})

	t.Run("an emptied menu stays an explicit empty list", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, "available-themes: [midnight]\n")
		require.NoError(t, DeleteThemeFromConfig(cfgPath, "midnight"))
		assert.Equal(t, []any{}, readConfig()["available-themes"])
	})
}

func TestAddThemeToMenuInConfig(t *testing.T) {
	t.Run("appends the name once, leaving the active theme alone", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, "theme: b3tty-dark\navailable-themes: [b3tty-dark]\n")
		require.NoError(t, AddThemeToMenuInConfig(cfgPath, "midnight"))
		require.NoError(t, AddThemeToMenuInConfig(cfgPath, "midnight"))
		out := readConfig()
		assert.Equal(t, []any{"b3tty-dark", "midnight"}, out["available-themes"])
		assert.Equal(t, "b3tty-dark", out["theme"])
	})

	t.Run("seeds a missing menu from the user themes first", func(t *testing.T) {
		readConfig, cfgPath := setupUpdateThemeTest(t)
		writeInitialConfig(t, "themes:\n  mine:\n    foreground: \"#ffffff\"\n")
		require.NoError(t, AddThemeToMenuInConfig(cfgPath, "midnight"))
		assert.Equal(t, []any{"mine", "midnight"}, readConfig()["available-themes"])
	})
}

func TestRemoveThemeFromMenuInConfig(t *testing.T) {
	readConfig, cfgPath := setupUpdateThemeTest(t)
	writeInitialConfig(t, "theme: dracula\ndefault-theme: dracula\navailable-themes: [dracula, one-light]\n")
	require.NoError(t, RemoveThemeFromMenuInConfig(cfgPath, "dracula"))
	out := readConfig()
	assert.Equal(t, []any{"one-light"}, out["available-themes"])
	assert.Equal(t, "dracula", out["theme"], "a built-in stays active")
	assert.Equal(t, "dracula", out["default-theme"])
}

func TestSaveProfileToConfig(t *testing.T) {
	readConfig := func(path string) map[string]any {
		t.Helper()
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, yaml.Unmarshal(data, &out))
		return out
	}

	profile := func(shell, title, wd, root string, commands []string) profile.Profile {
		return profile.New(shell, wd, root, title, commands)
	}

	t.Run("creates profiles section in empty file", func(t *testing.T) {
		path := writeTempConfig(t, "")
		require.NoError(t, SaveProfileToConfig(path, "dev", profile("/bin/bash", "Dev", "~/dev", "/", []string{"echo ready"})))
		out := readConfig(path)
		profiles, ok := out["profiles"].(map[string]any)
		require.True(t, ok)
		assert.Contains(t, profiles, "dev")
	})

	t.Run("writes all profile fields", func(t *testing.T) {
		path := writeTempConfig(t, "")
		require.NoError(t, SaveProfileToConfig(path, "dev", profile("/bin/zsh", "Dev", "~/projects", "/opt", []string{"npm start", "echo ready"})))
		out := readConfig(path)
		entry := out["profiles"].(map[string]any)["dev"].(map[string]any)
		assert.Equal(t, "/bin/zsh", entry["shell"])
		assert.Equal(t, "Dev", entry["title"])
		assert.Equal(t, "~/projects", entry["working-directory"])
		assert.Equal(t, "/opt", entry["root"])
		commands, _ := entry["commands"].([]any)
		assert.Equal(t, "npm start", commands[0])
		assert.Equal(t, "echo ready", commands[1])
	})

	t.Run("overwrites existing profile entry", func(t *testing.T) {
		path := writeTempConfig(t, `
profiles:
  dev:
    shell: /bin/bash
    title: Old Title
`)
		require.NoError(t, SaveProfileToConfig(path, "dev", profile("/bin/zsh", "New Title", "~/dev", "/", nil)))
		out := readConfig(path)
		entry := out["profiles"].(map[string]any)["dev"].(map[string]any)
		assert.Equal(t, "/bin/zsh", entry["shell"])
		assert.Equal(t, "New Title", entry["title"])
	})

	t.Run("preserves other profiles", func(t *testing.T) {
		path := writeTempConfig(t, `
profiles:
  existing:
    shell: /bin/sh
`)
		require.NoError(t, SaveProfileToConfig(path, "new", profile("/bin/bash", "", "", "", nil)))
		out := readConfig(path)
		profiles := out["profiles"].(map[string]any)
		assert.Contains(t, profiles, "existing")
		assert.Contains(t, profiles, "new")
	})

	t.Run("preserves other top-level sections", func(t *testing.T) {
		path := writeTempConfig(t, `
theme: b3tty-dark
`)
		require.NoError(t, SaveProfileToConfig(path, "dev", profile("", "", "", "", nil)))
		out := readConfig(path)
		assert.Equal(t, "b3tty-dark", out["theme"])
	})

	t.Run("output passes LoadConfig", func(t *testing.T) {
		path := writeTempConfig(t, "")
		require.NoError(t, SaveProfileToConfig(path, "dev", profile("/bin/zsh", "Dev", "~/dev", "/", []string{"echo hello"})))
		assert.NoError(t, loadConfigErr(t, path))
	})
}

// ---------------------------------------------------------------------------
// DeleteProfileFromConfig
// ---------------------------------------------------------------------------

func TestDeleteProfileFromConfig(t *testing.T) {
	readConfig := func(path string) map[string]any {
		t.Helper()
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, yaml.Unmarshal(data, &out))
		return out
	}

	t.Run("removes named profile entry", func(t *testing.T) {
		path := writeTempConfig(t, `
profiles:
  dev:
    shell: /bin/bash
  work:
    shell: /bin/zsh
`)
		require.NoError(t, DeleteProfileFromConfig(path, "dev"))
		out := readConfig(path)
		profiles := out["profiles"].(map[string]any)
		assert.NotContains(t, profiles, "dev")
		assert.Contains(t, profiles, "work")
	})

	t.Run("preserves other top-level sections", func(t *testing.T) {
		path := writeTempConfig(t, `
theme: b3tty-dark
profiles:
  dev:
    shell: /bin/bash
`)
		require.NoError(t, DeleteProfileFromConfig(path, "dev"))
		out := readConfig(path)
		assert.Equal(t, "b3tty-dark", out["theme"])
	})

	t.Run("no-op when profiles section is absent", func(t *testing.T) {
		path := writeTempConfig(t, `
theme: b3tty-dark
`)
		assert.NoError(t, DeleteProfileFromConfig(path, "dev"))
		out := readConfig(path)
		assert.Equal(t, "b3tty-dark", out["theme"])
	})

	t.Run("no-op when named profile is absent", func(t *testing.T) {
		path := writeTempConfig(t, `
profiles:
  work:
    shell: /bin/zsh
`)
		assert.NoError(t, DeleteProfileFromConfig(path, "nonexistent"))
		out := readConfig(path)
		profiles := out["profiles"].(map[string]any)
		assert.Contains(t, profiles, "work")
	})
}

// ---------------------------------------------------------------------------
// resolveConfigPath
// ---------------------------------------------------------------------------

func TestResolveConfigPath(t *testing.T) {
	t.Run("returns the given path unchanged when non-empty", func(t *testing.T) {
		got, err := resolveConfigPath("/some/explicit/path.yaml")
		require.NoError(t, err)
		assert.Equal(t, "/some/explicit/path.yaml", got)
	})

	t.Run("falls back to the default config path under $HOME when empty", func(t *testing.T) {
		tmpHome := t.TempDir()
		t.Setenv("HOME", tmpHome)
		got, err := resolveConfigPath("")
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(tmpHome, DOT_CONFIG_PATH, B3TTY_CONFIG_PATH, CONFIG_FILE_NAME), got)
	})

	t.Run("returns an error when the home directory cannot be determined", func(t *testing.T) {
		t.Setenv("HOME", "")
		_, err := resolveConfigPath("")
		assert.Error(t, err)
	})
}

// ---------------------------------------------------------------------------
// loadConfigMap
// ---------------------------------------------------------------------------

func TestLoadConfigMap(t *testing.T) {
	t.Run("returns an empty map when the file does not exist", func(t *testing.T) {
		cfg, err := loadConfigMap(filepath.Join(t.TempDir(), "does-not-exist.yaml"), "ctx")
		require.NoError(t, err)
		assert.Empty(t, cfg)
	})

	t.Run("returns an empty map when the file is empty", func(t *testing.T) {
		path := writeTempConfig(t, "")
		cfg, err := loadConfigMap(path, "ctx")
		require.NoError(t, err)
		assert.Empty(t, cfg)
	})

	t.Run("parses existing YAML content into a map", func(t *testing.T) {
		path := writeTempConfig(t, `
theme: dracula
server:
  port: 9000
`)
		cfg, err := loadConfigMap(path, "ctx")
		require.NoError(t, err)
		assert.Equal(t, "dracula", cfg["theme"])
		server, ok := cfg["server"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, 9000, server["port"])
	})

	t.Run("returns a parse error prefixed with errContext for invalid YAML", func(t *testing.T) {
		path := writeTempConfig(t, "theme: [unclosed")
		_, err := loadConfigMap(path, "MyCaller")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "MyCaller")
		assert.Contains(t, err.Error(), "parse existing config")
	})

	t.Run("treats a read error other than not-exist as an empty config", func(t *testing.T) {
		// Reading a directory as a file fails, but is not os.ErrNotExist —
		// loadConfigMap's contract is to swallow any read error, not just
		// the file-absent case, since every caller relied on that before
		// this helper was extracted.
		cfg, err := loadConfigMap(t.TempDir(), "ctx")
		require.NoError(t, err)
		assert.Empty(t, cfg)
	})
}

// ---------------------------------------------------------------------------
// writeConfigMap
// ---------------------------------------------------------------------------

// erroringYAMLValue implements yaml.Marshaler and always fails to marshal.
// yaml.v3 panics rather than returning an error for genuinely unsupported Go
// types (e.g. chan), so this is the reliable way to exercise writeConfigMap's
// yaml.Marshal error path.
type erroringYAMLValue struct{}

func (erroringYAMLValue) MarshalYAML() (any, error) {
	return nil, errors.New("boom")
}

func TestWriteConfigMap(t *testing.T) {
	t.Run("writes valid YAML to the given path", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "conf.yaml")
		require.NoError(t, writeConfigMap(path, map[string]any{"theme": "dracula"}, "ctx"))
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, yaml.Unmarshal(data, &out))
		assert.Equal(t, "dracula", out["theme"])
	})

	t.Run("creates parent directories that do not exist", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nested", "dirs", "conf.yaml")
		require.NoError(t, writeConfigMap(path, map[string]any{"theme": "dracula"}, "ctx"))
		_, err := os.Stat(path)
		assert.NoError(t, err)
	})

	t.Run("returns a marshal error prefixed with errContext when a value fails to marshal", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "conf.yaml")
		err := writeConfigMap(path, map[string]any{"bad": erroringYAMLValue{}}, "MyCaller")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "MyCaller")
		assert.Contains(t, err.Error(), "boom")
		_, statErr := os.Stat(path)
		assert.True(t, os.IsNotExist(statErr), "file must not be written when marshaling fails")
	})

	t.Run("returns an error when the parent directory cannot be created", func(t *testing.T) {
		// blocker is a regular file; MkdirAll must fail when asked to create
		// a directory at or beneath a path component that is already a file.
		blocker := filepath.Join(t.TempDir(), "blocker")
		require.NoError(t, os.WriteFile(blocker, []byte("not a directory"), 0644))
		path := filepath.Join(blocker, "sub", "conf.yaml")
		err := writeConfigMap(path, map[string]any{"theme": "dracula"}, "ctx")
		assert.Error(t, err)
	})
}

// ---------------------------------------------------------------------------
// getOrCreateSection
// ---------------------------------------------------------------------------

func TestGetOrCreateSection(t *testing.T) {
	t.Run("returns the existing section when present and of the right type", func(t *testing.T) {
		cfg := map[string]any{"themes": map[string]any{"dracula": map[string]any{"foreground": "#f8f8f2"}}}
		section := getOrCreateSection(cfg, "themes")
		assert.Equal(t, map[string]any{"dracula": map[string]any{"foreground": "#f8f8f2"}}, section)
	})

	t.Run("creates and stores an empty section when the key is absent", func(t *testing.T) {
		cfg := map[string]any{}
		section := getOrCreateSection(cfg, "profiles")
		assert.Equal(t, map[string]any{}, section)
		assert.Contains(t, cfg, "profiles")
		assert.Equal(t, section, cfg["profiles"])
	})

	t.Run("replaces a value of the wrong type with a new empty section", func(t *testing.T) {
		cfg := map[string]any{"server": "not a map"}
		section := getOrCreateSection(cfg, "server")
		assert.Equal(t, map[string]any{}, section)
		assert.Equal(t, section, cfg["server"])
	})

	t.Run("mutations to the returned section are reflected in cfg", func(t *testing.T) {
		cfg := map[string]any{}
		section := getOrCreateSection(cfg, "terminal")
		section["rows"] = 24
		assert.Equal(t, 24, cfg["terminal"].(map[string]any)["rows"])
	})
}

// ---------------------------------------------------------------------------
// filterValidThemeColors
// ---------------------------------------------------------------------------

func TestFilterValidThemeColors(t *testing.T) {
	t.Run("keeps valid hex and named color strings", func(t *testing.T) {
		out := filterValidThemeColors(map[string]any{
			"foreground": "#ffffff",
			"background": "#000",
			"cursor":     "white",
		})
		assert.Equal(t, map[string]any{
			"foreground": "#ffffff",
			"background": "#000",
			"cursor":     "white",
		}, out)
	})

	t.Run("drops invalid color strings", func(t *testing.T) {
		out := filterValidThemeColors(map[string]any{
			"foreground": "#ffffff",
			"background": "rgb(0,0,0)",
			"red":        "not#valid",
			"green":      "#gggggg",
		})
		assert.Equal(t, map[string]any{"foreground": "#ffffff"}, out)
	})

	t.Run("drops non-string values", func(t *testing.T) {
		out := filterValidThemeColors(map[string]any{
			"foreground": "#ffffff",
			"count":      float64(3),
			"flag":       true,
			"nothing":    nil,
		})
		assert.Equal(t, map[string]any{"foreground": "#ffffff"}, out)
	})

	t.Run("returns an empty, non-nil map for empty input", func(t *testing.T) {
		out := filterValidThemeColors(map[string]any{})
		assert.NotNil(t, out)
		assert.Empty(t, out)
	})

	t.Run("returns an empty, non-nil map for nil input", func(t *testing.T) {
		out := filterValidThemeColors(nil)
		assert.NotNil(t, out)
		assert.Empty(t, out)
	})

	t.Run("returns a new map rather than aliasing the input", func(t *testing.T) {
		in := map[string]any{"foreground": "#ffffff"}
		out := filterValidThemeColors(in)
		out["foreground"] = "#000000"
		assert.Equal(t, "#ffffff", in["foreground"], "mutating the result must not affect the input map")
	})
}

// ---------------------------------------------------------------------------
// saveDefaultThemeConfig
// ---------------------------------------------------------------------------

func TestSaveDefaultThemeConfig(t *testing.T) {
	readConfig := func(t *testing.T, home string) map[string]any {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(home, DOT_CONFIG_PATH, B3TTY_CONFIG_PATH, CONFIG_FILE_NAME))
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, yaml.Unmarshal(data, &out))
		return out
	}

	t.Run("creates the config directory and file under $HOME when neither exists", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)

		require.NoError(t, saveDefaultThemeConfig("", "dracula"))

		info, err := os.Stat(filepath.Join(home, DOT_CONFIG_PATH, B3TTY_CONFIG_PATH))
		require.NoError(t, err)
		assert.True(t, info.IsDir())

		out := readConfig(t, home)
		assert.Equal(t, "dracula", out["theme"])
	})

	t.Run("makes the theme active, default, and the one menu entry, with no colors", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)

		require.NoError(t, saveDefaultThemeConfig("", "b3tty-dark"))

		out := readConfig(t, home)
		assert.Equal(t, "b3tty-dark", out["theme"])
		assert.Equal(t, "b3tty-dark", out["default-theme"])
		assert.Equal(t, []any{"b3tty-dark"}, out["available-themes"])
		assert.NotContains(t, out, "themes")
	})

	t.Run("an empty theme name writes a config with no theme keys", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)

		require.NoError(t, saveDefaultThemeConfig("", ""))

		path := filepath.Join(home, DOT_CONFIG_PATH, B3TTY_CONFIG_PATH, CONFIG_FILE_NAME)
		assert.Empty(t, readConfig(t, home))
		assert.NoError(t, loadConfigErr(t, path))
	})

	t.Run("output passes LoadConfig", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)

		require.NoError(t, saveDefaultThemeConfig("", "dracula"))

		assert.NoError(t, loadConfigErr(t, filepath.Join(home, DOT_CONFIG_PATH, B3TTY_CONFIG_PATH, CONFIG_FILE_NAME)))
	})

	t.Run("overwrites an existing config file at the same path", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		require.NoError(t, saveDefaultThemeConfig("", "b3tty-dark"))

		require.NoError(t, saveDefaultThemeConfig("", "b3tty-light"))

		out := readConfig(t, home)
		assert.Equal(t, "b3tty-light", out["theme"])
	})

	t.Run("returns an error when the home directory cannot be determined", func(t *testing.T) {
		t.Setenv("HOME", "")
		err := saveDefaultThemeConfig("", "dracula")
		assert.Error(t, err)
	})

	t.Run("returns an error when the config directory cannot be created", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		// blocker occupies the path where the .config directory needs to be
		// created, so MkdirAll must fail.
		require.NoError(t, os.WriteFile(filepath.Join(home, DOT_CONFIG_PATH), []byte("not a directory"), 0644))

		err := saveDefaultThemeConfig("", "dracula")
		assert.Error(t, err)
	})

	t.Run("returns an error when the config file cannot be written", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("running as root bypasses permission checks")
		}
		home := t.TempDir()
		t.Setenv("HOME", home)
		configDir := filepath.Join(home, DOT_CONFIG_PATH, B3TTY_CONFIG_PATH)
		require.NoError(t, os.MkdirAll(configDir, 0755))
		require.NoError(t, os.Chmod(configDir, 0555)) // read+execute, no write
		t.Cleanup(func() { _ = os.Chmod(configDir, 0755) })

		err := saveDefaultThemeConfig("", "dracula")
		assert.Error(t, err)
	})
}
