package cmd

import (
	"time"

	"github.com/cmmorrow/b3tty/src"
	"github.com/cmmorrow/b3tty/src/logger"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var debug bool
var autoResize bool
var fontFamily string
var fontSize int
var ligatures bool
var translucentShades bool
var defaultSession string
var rows int
var columns int
var uri string
var port int
var theme src.Theme
var tls bool
var certFile string
var keyFile string
var noAuth bool
var noBrowser bool
var showMenubar string
var startupProfile string

// startCmd represents the start command
var startCmd = &cobra.Command{
	Use:   "start",
	Short: "Start the b3tty server",
	Long: `Starts the b3tty proxy server. The server is only accessible from the machine
where it's started as a security feature and this behavior cannot be disabled.
B3tty also enables access via a randomly generated API token each time the
server is started to prevent a user without access to the shell where b3tty is
running from accessing the user's shell. This behavior can be disabled through
configuration. For additional security, b3tty supports TLS over https and wss.`,
	// PersistentPreRun overrides rootCmd's warn-only hook (cobra runs only the
	// nearest one walking up from the executing command), because the server
	// must not start against a config file it could not fully decode.
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		logger.SetDebug(debug)
		if configLoadErr != nil {
			logger.Fatalf("config validation error: %v", configLoadErr)
		}
		loadThemes(true)
	},
	Run: func(cmd *cobra.Command, args []string) {
		if err := src.ValidateTheme(&theme); err != nil {
			logger.Fatalf("theme validation error: %v", err)
		}
		if !src.ValidatePortNumber(port) {
			logger.Fatalf("port number must be 1 - 65535")
		}
		if !src.ValidateShowMenubar(showMenubar) {
			logger.Fatalf("show-menubar must be one of: hover, visible, disable")
		}
		if !src.ValidateDefaultSession(defaultSession) {
			logger.Fatalf("default-session must be one of: %s", src.DefaultSessionHelp)
		}
		if rows < 10 {
			logger.Fatalf("rows must be 10 or greater")
		}
		if columns < 10 {
			logger.Fatalf("columns must be 10 or greater")
		}
		if tls {
			// Remap the default TLS port
			if port == 8080 {
				port = 8443
			}
		}
		if startupProfile != "" {
			if _, ok := profiles[startupProfile]; !ok {
				logger.Fatalf("profile %q not found in config", startupProfile)
			}
		} else {
			startupProfile = src.DEFAULT_PROFILE_NAME
		}
		ts := src.TerminalServer{
			Client:          src.NewTerminalClient(&rows, &columns, &autoResize, &fontFamily, &fontSize, &ligatures, &translucentShades, &defaultSession),
			Theme:           theme,
			Server:          src.NewServer(&uri, &port, &noAuth, &src.TLS{CertFilePath: certFile, KeyFilePath: keyFile, Enabled: tls}),
			Profiles:        profiles,
			Themes:          themes,
			InstalledThemes: installedThemes,
			Plugins:         pluginStore,
			AvailableThemes: availableThemes,
			DefaultTheme:    defaultThemeName,
			ProfileName:     "",
			StartupProfile:  startupProfile,
			ActiveTheme:     activeThemeName,
			ConfigFile:      viper.ConfigFileUsed(),
			FirstRun:        !configFileFound,
			NoBrowser:       noBrowser,
			ShowMenubar:     showMenubar,
			AuthSleep:       time.Sleep,
			CommandSleep:    time.Sleep,
			StartTime:       startTime,
			Version:         Version,
		}
		src.Serve(&ts, !noBrowser, tls)
	},
}

func init() {
	rootCmd.AddCommand(startCmd)

	// Setting these parameters from the command-line has been deprecated but can still
	// be set from a config file.
	uri = src.DEFAULT_URI
	fontFamily = src.DEFAULT_FONT_FAMILY
	fontSize = src.DEFAULT_FONT_SIZE
	ligatures = src.DEFAULT_LIGATURES
	translucentShades = src.DEFAULT_TRANSLUCENT_SHADES
	startCmd.Flags().IntVar(&rows, "rows", src.DEFAULT_ROWS, "Fixed terminal height in rows (minimum 10). Used only when auto-resize is disabled.")
	startCmd.Flags().IntVar(&columns, "columns", src.DEFAULT_COLS, "Fixed terminal width in columns (minimum 10). Used only when auto-resize is disabled.")
	startCmd.Flags().BoolVar(&autoResize, "auto-resize", src.DEFAULT_AUTO_RESIZE, "Automatically resize the terminal to fit the browser window.")
	startCmd.Flags().MarkHidden("rows")
	startCmd.Flags().MarkHidden("columns")
	startCmd.Flags().MarkHidden("auto-resize")

	startCmd.Flags().IntVar(&port, "port", 8080, "The port b3tty is accessible from. If using TLS, the default port is 8443.")
	startCmd.Flags().BoolVar(&tls, "tls", false, "Enable HTTPS via TLS. Requires cert-file and key-file to be provided.")
	startCmd.Flags().StringVar(&certFile, "cert-file", "", "Path to TLS certificate file.")
	startCmd.Flags().StringVar(&keyFile, "key-file", "", "Path to TLS private key file.")
	startCmd.Flags().BoolVar(&noAuth, "no-auth", false, "Disable API token verification. Using this flag will reduce security posture.")
	startCmd.Flags().BoolVar(&noBrowser, "no-browser", false, "Disables opening b3tty in the default browser.")
	startCmd.Flags().StringVar(&showMenubar, "show-menubar", src.DEFAULT_SHOW_MENUBAR, "Menu bar visibility: hover, visible, or disable.")
	startCmd.Flags().StringVar(&defaultSession, "default-session", src.DEFAULT_SESSION_MODE, "What a new tab opens: quick (a session that ends with the tab), new (a new persistent session) or auto (re-attach to the last detached persistent session, or open a new one).")
	startCmd.Flags().BoolVar(&debug, "debug", false, "Enable debug logging.")
	startCmd.Flags().StringVar(&startupProfile, "profile", "", "Profile to load on startup. Must exist in the config file.")
}
