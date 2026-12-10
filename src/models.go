package src

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/cmmorrow/b3tty/src/logger"
	"github.com/google/shlex"
	"gopkg.in/yaml.v3"
)

// TerminalClient holds the terminal-display settings shared across in-memory
// runtime state (TerminalServer.Client), the YAML config file's terminal
// section (see Config in config.go), and the /settings JSON API.
type TerminalClient struct {
	FontFamily string `yaml:"font-family" json:"fontFamily"`
	FontSize   int    `yaml:"font-size" json:"fontSize"`
	AutoResize bool   `yaml:"auto-resize" json:"autoResize"`
	Rows       int    `yaml:"rows" json:"rows"`
	Columns    int    `yaml:"columns" json:"columns"`
	// Ligatures turns the font's ligatures on or off, through the
	// font-feature-settings rule on .xterm-rows in src/assets/terminal.css.
	Ligatures bool `yaml:"ligatures" json:"ligatures"`
	// TranslucentShades draws the shade characters ░▒▓ (U+2591–U+2593) as
	// solid blocks at 25%, 50%, and 75% opacity instead of the font's
	// dithered glyphs (see shade-swap.ts in the client).
	TranslucentShades bool `yaml:"translucent-shades" json:"translucentShades"`
	// DefaultSession is the kind of session a tab opens when its URL names
	// none: quick (ends with the tab) or persistent (outlives it). Changing
	// it affects only tabs opened afterwards.
	DefaultSession DefaultSessionMode `yaml:"default-session" json:"defaultSession"`
}

// DefaultSessionMode is the default-session setting: SESSION_MODE_QUICK or
// SESSION_MODE_PERSISTENT. Its YAML decode rejects any other value, so a bad
// one in conf.yaml fails with a line number like a wrong type does.
type DefaultSessionMode string

// UnmarshalYAML decodes a default-session value, accepting only quick or
// persistent.
func (m *DefaultSessionMode) UnmarshalYAML(value *yaml.Node) error {
	var s string
	if err := value.Decode(&s); err != nil {
		return err
	}
	if !ValidateDefaultSession(s) {
		return fmt.Errorf("line %d: default-session must be %q or %q, not %q", value.Line, SESSION_MODE_QUICK, SESSION_MODE_PERSISTENT, s)
	}
	*m = DefaultSessionMode(s)
	return nil
}

func NewTerminalClient(rows *int, columns *int, autoResize *bool, fontFamily *string, fontSize *int, ligatures *bool, translucentShades *bool, defaultSession *string) *TerminalClient {
	return &TerminalClient{
		Rows:              *rows,
		Columns:           *columns,
		AutoResize:        *autoResize,
		FontFamily:        *fontFamily,
		FontSize:          *fontSize,
		Ligatures:         *ligatures,
		TranslucentShades: *translucentShades,
		DefaultSession:    DefaultSessionMode(*defaultSession),
	}
}

type Server struct {
	URL    url.URL
	NoAuth bool
	TLS
}

func NewServer(uri *string, port *int, noAuth *bool, tls *TLS) *Server {
	scheme := "http"
	if tls.Enabled {
		scheme = "https"
	}
	return &Server{
		URL: url.URL{
			Scheme: scheme,
			Host:   net.JoinHostPort(*uri, strconv.Itoa(*port)),
		},
		NoAuth: *noAuth,
		TLS:    *tls,
	}
}

// Port returns the server's port as an int, parsed from URL.Host. url.URL has
// no dedicated Port field — net/url convention encodes host:port together in
// Host, with Port() as the accessor that splits it back out as a string.
func (s *Server) Port() int {
	port, _ := strconv.Atoi(s.URL.Port())
	return port
}

type TLS struct {
	Enabled      bool   `yaml:"tls"`
	CertFilePath string `yaml:"cert-file"`
	KeyFilePath  string `yaml:"key-file"`
}

// Profile holds a terminal profile's settings, shared across in-memory runtime
// state (TerminalServer.Profiles), the YAML config file's profiles: section
// (Config.Profiles in src/config.go), and the /profile-config JSON API.
type Profile struct {
	Root             string   `yaml:"root" json:"root"`
	WorkingDirectory string   `yaml:"working-directory" json:"workingDirectory"`
	Shell            string   `yaml:"shell" json:"shell"`
	Title            string   `yaml:"title" json:"title"`
	Commands         []string `yaml:"commands" json:"commands"`
}

// ParseCommands processes the Profile Commands and returns a slice of string slices.
// Each command in the Commands slice is trimmed of whitespace and split into arguments.
//
// Returns:
//   - [][]string: A slice of string slices, where each inner slice represents a parsed command with its arguments.
//   - error: An error if any occurs during the parsing process, nil otherwise.
func (p *Profile) ParseCommands() ([][]string, error) {
	commands := [][]string{}
	for _, cmd := range p.Commands {
		proto, err := shlex.Split(strings.TrimSpace(cmd))
		if err != nil {
			return commands, err
		}
		commands = append(commands, proto)
	}
	return commands, nil
}

// ApplyToCommand applies the Profile's settings to the given exec.Cmd.
// It sets the working directory based on the Profile's WorkingDirectory field,
// expanding $HOME and ~ to the user's home directory.
// If a custom shell is specified in the Profile, it replaces the last argument
// of the command with the custom shell.
// Returns the modified exec.Cmd and any error encountered.
func (p *Profile) ApplyToCommand(cmd *exec.Cmd) (*exec.Cmd, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	if p.WorkingDirectory == "" || p.WorkingDirectory == "$HOME" {
		cmd.Dir = home
	} else {
		cmd.Dir = p.WorkingDirectory
		if strings.HasPrefix(p.WorkingDirectory, "~/") {
			cmd.Dir = strings.Replace(p.WorkingDirectory, "~", home, 1)
		}
	}

	if p.Shell != "" && p.Shell != "$SHELL" && strings.Contains(p.Shell, " ") == false {
		cmd.Args[len(cmd.Args)-1] = p.Shell
	}
	return cmd, nil
}

func NewProfile(shell string, wd string, root string, title string, commands []string) Profile {
	return Profile{
		Shell:            shell,
		WorkingDirectory: wd,
		Root:             root,
		Title:            title,
		Commands:         commands,
	}
}

// Theme holds a color scheme's settings, shared across in-memory runtime
// state (TerminalServer.Theme, TerminalServer.Themes), the YAML config file's
// themes: section (Config.Themes in src/config.go), and the
// /theme-config JSON API (via themeConfigResponse, which embeds Theme).
// MapToTheme/toColorMap remain the conversion path to/from map[string]any —
// used by built-in JSON themes and POST request bodies — neither of which
// goes through these yaml/json struct tags directly. The config file's themes:
// section does go through them, via Config.Themes.
type Theme struct {
	Foreground          string `yaml:"foreground" json:"foreground,omitempty"`
	Background          string `yaml:"background" json:"background,omitempty"`
	Cursor              string `yaml:"cursor" json:"cursor,omitempty"`
	CursorAccent        string `yaml:"cursor-accent" json:"cursorAccent,omitempty"`
	SelectionForeground string `yaml:"selection-foreground" json:"selectionForeground,omitempty"`
	SelectionBackground string `yaml:"selection-background" json:"selectionBackground,omitempty"`
	Black               string `yaml:"black" json:"black,omitempty"`
	BrightBlack         string `yaml:"bright-black" json:"brightBlack,omitempty"`
	Red                 string `yaml:"red" json:"red,omitempty"`
	BrightRed           string `yaml:"bright-red" json:"brightRed,omitempty"`
	Yellow              string `yaml:"yellow" json:"yellow,omitempty"`
	BrightYellow        string `yaml:"bright-yellow" json:"brightYellow,omitempty"`
	Green               string `yaml:"green" json:"green,omitempty"`
	BrightGreen         string `yaml:"bright-green" json:"brightGreen,omitempty"`
	Blue                string `yaml:"blue" json:"blue,omitempty"`
	BrightBlue          string `yaml:"bright-blue" json:"brightBlue,omitempty"`
	Magenta             string `yaml:"magenta" json:"magenta,omitempty"`
	BrightMagenta       string `yaml:"bright-magenta" json:"brightMagenta,omitempty"`
	Cyan                string `yaml:"cyan" json:"cyan,omitempty"`
	BrightCyan          string `yaml:"bright-cyan" json:"brightCyan,omitempty"`
	White               string `yaml:"white" json:"white,omitempty"`
	BrightWhite         string `yaml:"bright-white" json:"brightWhite,omitempty"`
	// BackgroundImage is a server-side file path. It is sent to the browser so
	// the theme editor can show and edit it; anyone who can load the page
	// already holds the token and a shell, so the path reveals nothing new.
	BackgroundImage string `yaml:"background-image" json:"backgroundImage,omitempty"`
	// BackgroundImageTransparency (0–100) sets how strongly the theme's
	// background color tints the background image: the tint's alpha is
	// value/100, so higher values make the image fainter. It is a pointer so an
	// absent key (the client falls back to 50) stays distinct from an explicit 0.
	BackgroundImageTransparency *int `yaml:"background-image-transparency,omitempty" json:"backgroundImageTransparency,omitempty"`
	// Package is the package: block a user theme gains on its first export
	// (see ThemePackageDetails). It is here so the config file's themes:
	// section decodes under KnownFields; json:"-" keeps it out of theme.json in
	// exported packages and out of every API response. The config file, not
	// this copy, is the source of truth: a CLI export changes the file without
	// touching a running server's memory, so exports and the export dialog read
	// it from disk (ReadThemePackageDetails), and SaveThemeToConfig keeps the
	// block that is on disk rather than writing this one.
	Package *ThemePackageDetails `yaml:"package,omitempty" json:"-"`
}

// HasBackgroundImage reports whether the theme has a background image
// configured, i.e. whether BackgroundImage is a non-empty file path.
func (tm *Theme) HasBackgroundImage() bool {
	return len(tm.BackgroundImage) > 0
}

// toColorMap converts the Theme to a map[string]any using the hyphenated key
// names of Theme's own yaml tags, which is the form the config.go
// read-modify-write helpers write into the themes: section.
// Empty fields are omitted.
// BackgroundImage is intentionally excluded since it holds a file path, not a color.
func (tm Theme) toColorMap() map[string]any {
	m := make(map[string]any)
	set := func(k, v string) {
		if v != "" {
			m[k] = v
		}
	}
	set("foreground", tm.Foreground)
	set("background", tm.Background)
	set("cursor", tm.Cursor)
	set("cursor-accent", tm.CursorAccent)
	set("selection-foreground", tm.SelectionForeground)
	set("selection-background", tm.SelectionBackground)
	set("black", tm.Black)
	set("bright-black", tm.BrightBlack)
	set("red", tm.Red)
	set("bright-red", tm.BrightRed)
	set("yellow", tm.Yellow)
	set("bright-yellow", tm.BrightYellow)
	set("green", tm.Green)
	set("bright-green", tm.BrightGreen)
	set("blue", tm.Blue)
	set("bright-blue", tm.BrightBlue)
	set("magenta", tm.Magenta)
	set("bright-magenta", tm.BrightMagenta)
	set("cyan", tm.Cyan)
	set("bright-cyan", tm.BrightCyan)
	set("white", tm.White)
	set("bright-white", tm.BrightWhite)
	return m
}

type TermConfig struct {
	TLS                bool     `json:"tls"`
	FontFamily         string   `json:"fontFamily"`
	FontSize           int      `json:"fontSize"`
	Rows               int      `json:"rows"`
	Columns            int      `json:"columns"`
	AutoResize         bool     `json:"autoResize"`
	Ligatures          bool     `json:"ligatures"`
	TranslucentShades  bool     `json:"translucentShades"`
	Theme              Theme    `json:"theme"`
	Uri                string   `json:"uri"`
	Port               int      `json:"port"`
	Debug              bool     `json:"debug"`
	HasBackgroundImage bool     `json:"backgroundImage"`
	ThemeNames         []string `json:"themeNames"`
	// Themes is every theme of every source (see themeEntries).
	Themes       []ThemeEntry `json:"themes"`
	ProfileNames []string     `json:"profileNames"`
	ActiveTheme  string       `json:"activeTheme"`
	ShowMenubar  string       `json:"showMenubar"`
}

func NewTermConfig(srv *Server, clnt *TerminalClient, thm *Theme, themeNames []string, themes []ThemeEntry, profileNames []string, activeTheme string, showMenubar string) *TermConfig {
	return &TermConfig{
		TLS:                srv.TLS.Enabled,
		FontFamily:         clnt.FontFamily,
		FontSize:           clnt.FontSize,
		Rows:               clnt.Rows,
		Columns:            clnt.Columns,
		AutoResize:         clnt.AutoResize,
		Ligatures:          clnt.Ligatures,
		TranslucentShades:  clnt.TranslucentShades,
		Theme:              *thm,
		Uri:                srv.URL.Hostname(),
		Port:               srv.Port(),
		Debug:              logger.DebugEnabled(),
		HasBackgroundImage: thm.HasBackgroundImage(),
		ThemeNames:         themeNames,
		Themes:             themes,
		ProfileNames:       profileNames,
		ActiveTheme:        activeTheme,
		ShowMenubar:        showMenubar,
	}
}

// themePaletteResponse is the JSON shape returned by themePaletteHandler and consumed
// by the B3ttyThemeSelector component to build palette preview cards.
type themePaletteResponse struct {
	Bg     string   `json:"bg"`
	Fg     string   `json:"fg"`
	SelBg  string   `json:"selBg"`
	Cursor string   `json:"cursor"`
	Normal []string `json:"normal"`
	Bright []string `json:"bright"`
}

// themeConfigResponse is the JSON shape returned by themeConfigHandler. It embeds
// all Theme fields and adds a HasBackgroundImage boolean so the client knows
// whether to enable background-image mode.
type themeConfigResponse struct {
	Theme
	HasBackgroundImage bool     `json:"hasBackgroundImage"`
	ThemeNames         []string `json:"themeNames,omitempty"`
	// Themes accompanies ThemeNames: every theme of every source, after the
	// change (see themeEntries).
	Themes []ThemeEntry `json:"themes,omitempty"`
}

// editProfileResponse is returned by POST /edit-profile and POST /delete-profile.
// ProfileNames is the sorted list of all non-default profile names after the operation.
type editProfileResponse struct {
	ProfileNames []string `json:"profileNames"`
}

// SettingsServerConfig holds the subset of server settings exposed via the
// Settings overlay. These fields require a server restart to take effect.
// It also composes into ServerConfig (src/config.go) for YAML config file
// validation, hence the yaml tags alongside the existing json tags.
type SettingsServerConfig struct {
	Port        int    `yaml:"port" json:"port"`
	NoAuth      bool   `yaml:"no-auth" json:"noAuth"`
	NoBrowser   bool   `yaml:"no-browser" json:"noBrowser"`
	ShowMenubar string `yaml:"show-menubar" json:"showMenubar"`
}

// NewSettingsServerConfig constructs a SettingsServerConfig from plain values.
// Unlike NewServer/NewTerminalClient, this takes non-pointer params: every
// call site already holds plain values (a method-call result, dereferenced
// struct fields, or local vars), not addresses of long-lived cobra-flag
// package vars, so pointer params would only force throwaway locals.
func NewSettingsServerConfig(port int, noAuth bool, noBrowser bool, showMenubar string) SettingsServerConfig {
	return SettingsServerConfig{
		Port:        port,
		NoAuth:      noAuth,
		NoBrowser:   noBrowser,
		ShowMenubar: showMenubar,
	}
}

// settingsConfigResponse is the JSON shape for GET and POST /settings.
type settingsConfigResponse struct {
	Server   SettingsServerConfig `json:"server"`
	Terminal TerminalClient       `json:"terminal"`
}

// CSPHeader represents a single Content-Security-Policy directive, consisting of
// a directive name (e.g. "script-src") and one or more source values
// (e.g. "self", "nonce-abc123"). Values are rendered without surrounding quotes
// in Add/Set but wrapped in single quotes by String() to produce valid CSP syntax.
type CSPHeader struct {
	Name   string
	Values []string
}

// Set replaces all source values for this directive with the provided values,
// discarding any previously assigned values. Returns the receiver for chaining.
func (ch *CSPHeader) Set(values ...string) *CSPHeader {
	var vals []string
	for _, value := range values {
		vals = append(vals, value)
	}
	ch.Values = vals
	return ch
}

// Add appends a single source value to this directive. Returns the receiver for
// chaining. Mutations are reflected in any CSPHeaders map that holds a pointer
// to this CSPHeader.
func (ch *CSPHeader) Add(value string) *CSPHeader {
	ch.Values = append(ch.Values, value)
	return ch
}

// String renders the directive as a CSP-formatted string, e.g.
// "script-src 'self' 'nonce-abc123';". Each value is wrapped in single quotes.
func (ch CSPHeader) String() string {
	var vals []string
	for _, value := range ch.Values {
		vals = append(vals, fmt.Sprintf("'%s'", value))
	}
	return fmt.Sprintf("%s %s;", ch.Name, strings.Join(vals, " "))
}

// NewCSPHeader constructs a CSPHeader with the given directive name and initial
// source values.
func NewCSPHeader(name string, values ...string) *CSPHeader {
	return &CSPHeader{
		Name:   name,
		Values: values,
	}
}

// CSPHeaders is a collection of CSPHeader directives keyed by directive name.
// Directive pointers are stored in the map, so mutations via Get().Add() or
// Get().Set() are reflected in the CSPHeaders value without re-inserting the
// directive. Use String() to serialize the full policy for use in a
// Content-Security-Policy response header.
type CSPHeaders struct {
	Headers map[string]*CSPHeader
}

// Get returns a pointer to the CSPHeader for the given directive name, or nil
// if no such directive exists. Mutating the returned pointer updates the entry
// in place, which is reflected in subsequent calls to String().
func (chs CSPHeaders) Get(key string) *CSPHeader {
	return chs.Headers[key]
}

// Add inserts or replaces the directive stored under key. Returns a pointer to
// the (possibly updated) CSPHeaders for chaining.
func (chs CSPHeaders) Add(key string, header *CSPHeader) *CSPHeaders {
	chs.Headers[key] = header
	return &chs
}

// String serializes all directives into a single Content-Security-Policy header
// value, with each directive separated by a space. Directive order is not
// guaranteed because the underlying storage is a map.
func (chs CSPHeaders) String() string {
	var vals []string
	for _, values := range chs.Headers {
		vals = append(vals, values.String())
	}
	return strings.Join(vals, " ")
}

// NewCSPHeders constructs a CSPHeaders collection from the provided directives,
// keyed by each directive's Name field.
func NewCSPHeders(headers ...*CSPHeader) *CSPHeaders {
	cspHeaders := CSPHeaders{}
	cspHeaders.Headers = make(map[string]*CSPHeader)
	for _, csp := range headers {
		cspHeaders.Add(csp.Name, csp)
	}
	return &cspHeaders
}
