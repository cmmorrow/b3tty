package cmd

import (
	"os"
	"time"

	"github.com/cmmorrow/b3tty/src"
	"github.com/cmmorrow/b3tty/src/logger"
	"github.com/cmmorrow/b3tty/src/profile"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var Version = "latest"

// startTime is captured as early as achievable in the process's lifetime —
// as a package-level var it's initialized during Go's package-init phase,
// which runs before main() executes. Used by `start` to log, in debug mode,
// how long the server took to become interactive (see cmd/start.go and
// TerminalServer.StartTime).
var startTime = time.Now()

var cfgFile string
var cmdLog = logger.NewCommandLogger()
var profiles map[string]profile.Profile
var configFileFound bool
var activeThemeName string
var themes = make(map[string]src.Theme)
var availableThemes []string
var defaultThemeName string

// pluginStore is where installed themes live, set by initConfig (nil when the
// home directory can't be found), and installedThemes the themes loaded from
// it by loadThemes.
var pluginStore *src.PluginStore
var installedThemes = make(map[string]src.InstalledTheme)

// loadedConfig is the decoded config file, set by initConfig; nil when there
// is none or it couldn't be decoded. loadThemes derives the theme state from
// it.
var loadedConfig *src.Config

// configKeys records which dotted keys the config file actually contained,
// and configLoadErr the error from decoding it (nil on success, and always
// nil when no config file was found). Both are populated by initConfig.
var configKeys src.ConfigKeys
var configLoadErr error

// rootCmd represents the base command when called without any subcommands
var rootCmd = &cobra.Command{
	Version: Version,
	Use:     "b3tty",
	Short:   "A better, browser based TTY",
	Long: `b3tty is a terminal emulator accessible entirely from your web browser. It is
built using xterm.js which provides the terminal look and feel using Javascript
and CSS. A small web server acts as a proxy between a pseudo terminal and the
browser, which communicates over web sockets.

The terminal appearance and server can be configured with command-line flags or
a configuration yaml file. Use the following command to display available server
and terminal configuration options:

	b3tty start --help`,
	// Uncomment the following line if your bare application
	// has an action associated with it:
	// Run: func(cmd *cobra.Command, args []string) { },

	// A config file that failed to load is a warning, not a failure, for every
	// subcommand except start: `b3tty settings edit` in particular has to stay
	// usable against a broken config, since it is how the user repairs it.
	// startCmd declares its own PersistentPreRun to make the same condition
	// fatal — cobra runs only the nearest one it finds walking up from the
	// command being executed, so this hook does not run for `b3tty start`.
	PersistentPreRun: func(cmd *cobra.Command, args []string) {
		if configLoadErr != nil {
			cmdLog.Warnf("config validation error: %v", configLoadErr)
		}
		loadThemes(false)
	},
}

// Execute adds all child commands to the root command and sets flags appropriately.
// This is called by main.main(). It only needs to happen once to the rootCmd.
func Execute() {
	rootCmd.SetVersionTemplate("{{ .Version }}\n")
	err := rootCmd.Execute()
	if err != nil {
		os.Exit(1)
	}
}

func init() {
	cobra.OnInitialize(initConfig)

	// Here you will define your flags and configuration settings.
	// Cobra supports persistent flags, which, if defined here,
	// will be global for your application.

	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "b3tty config file to use")
}

// initConfig reads in config file and ENV variables if set.
func initConfig() {
	// A session host needs none of the config; keep its startup light.
	if isSessionHostInvocation() {
		return
	}
	profiles = make(map[string]profile.Profile)
	profiles[src.DEFAULT_PROFILE_NAME] = profile.New(src.DEFAULT_SHELL, src.DEFAULT_WORKING_DIRECTORY, src.DEFAULT_ROOT, src.DEFAULT_TITLE, []string{})

	viper.SetConfigName("conf")
	viper.SetConfigType("yaml")
	viper.AddConfigPath("$HOME/.config/b3tty")
	viper.AddConfigPath("$HOME/.b3tty")
	viper.AddConfigPath("/etc/b3tty")
	viper.SetConfigFile(cfgFile)
	if err := viper.ReadInConfig(); err != nil {
		switch err.(type) {
		case viper.ConfigFileNotFoundError:
			if len(cfgFile) > 0 {
				logger.Warnf("%s not found", cfgFile)
			}
		default:
			f := ""
			if len(cfgFile) > 0 {
				f = cfgFile
			}
			logger.Errorf("error loading config file %s", f)
			os.Exit(1)
		}
	}

	var storeErr error
	if pluginStore, storeErr = src.DefaultPluginStore(); storeErr != nil {
		logger.Warnf("installed themes are not available: %v", storeErr)
	}

	configFileFound = viper.ConfigFileUsed() != "" || cfgFile != ""
	if !configFileFound {
		return
	}

	configPath := viper.ConfigFileUsed()
	logger.Debugf("using config file: %s", configPath)

	// Pre-seed the decode target with the current flag values. Cobra parses
	// flags before OnInitialize runs, so each field already holds the CLI
	// value when one was passed and the flag's default otherwise; yaml.v3
	// leaves fields the file does not mention untouched, which is what makes
	// the Changed() guards below sufficient to give CLI > config > default.
	cfg := src.Config{
		Server: src.ServerConfig{
			TLS:                  src.TLS{Enabled: tls, CertFilePath: certFile, KeyFilePath: keyFile},
			SettingsServerConfig: src.NewSettingsServerConfig(port, noAuth, noBrowser, showMenubar),
		},
		Terminal: src.TerminalClient{
			FontFamily:        fontFamily,
			FontSize:          fontSize,
			AutoResize:        autoResize,
			Rows:              rows,
			Columns:           columns,
			Ligatures:         ligatures,
			TranslucentShades: translucentShades,
			DefaultSession:    src.MustNormalizeDefaultSession(defaultSession),
		},
	}

	var err error
	configKeys, err = src.LoadConfig(configPath, &cfg)
	if err != nil {
		// Recorded rather than handled here: `b3tty start` treats this as
		// fatal, every other subcommand warns and carries on with flag
		// defaults so `b3tty settings edit` can still open the file that
		// needs repairing. See the PersistentPreRun hooks on rootCmd and
		// startCmd.
		configLoadErr = err
		return
	}

	// Config-file values are only applied when the corresponding flag was not
	// explicitly passed on the command line, so CLI flag > config file > flag
	// default holds for every flag-backed setting below.
	if !startCmd.Flags().Changed("port") {
		port = cfg.Server.Port
	}
	if !startCmd.Flags().Changed("tls") {
		tls = cfg.Server.Enabled
	}
	if !startCmd.Flags().Changed("cert-file") {
		certFile = cfg.Server.CertFilePath
	}
	if !startCmd.Flags().Changed("key-file") {
		keyFile = cfg.Server.KeyFilePath
	}
	if !startCmd.Flags().Changed("no-auth") {
		noAuth = cfg.Server.NoAuth
	}
	if !startCmd.Flags().Changed("no-browser") {
		noBrowser = cfg.Server.NoBrowser
	}
	if !startCmd.Flags().Changed("show-menubar") {
		showMenubar = cfg.Server.ShowMenubar
	}
	if !startCmd.Flags().Changed("rows") {
		rows = cfg.Terminal.Rows
	}
	if !startCmd.Flags().Changed("columns") {
		columns = cfg.Terminal.Columns
	}
	if !startCmd.Flags().Changed("auto-resize") {
		autoResize = cfg.Terminal.AutoResize
	}
	if !startCmd.Flags().Changed("default-session") {
		defaultSession = string(cfg.Terminal.DefaultSession)
	}
	// font-family, font-size, ligatures, and translucent-shades have no corresponding start flag
	// (CLI setting was deprecated for the first two — see startCmd's init()),
	// so there is no precedence to guard; the seed value is already the
	// effective default.
	fontFamily = cfg.Terminal.FontFamily
	fontSize = cfg.Terminal.FontSize
	ligatures = cfg.Terminal.Ligatures
	translucentShades = cfg.Terminal.TranslucentShades

	// The theme state is derived later, by loadThemes, once it is known
	// whether the command being run is `start`.
	loadedConfig = &cfg

	for name, p := range cfg.Profiles {
		profiles[name] = applyProfileDefaults(p)
	}
}

// loadThemes loads the installed themes and derives the theme state from them
// and the config file. It runs from the PersistentPreRun hooks rather than
// initConfig because how installed themes load depends on the command:
// `b3tty start` verifies every package (re-hashing it and checking its
// background image), while every other command passes verify=false and reads
// only each package's manifest and theme, so commands stay fast however large
// the installed themes' images are. `theme list` and `theme verify` check
// packages themselves.
func loadThemes(verify bool) {
	installedThemes = pluginStore.LoadThemes(verify)
	if loadedConfig == nil {
		return
	}
	// Decoding straight into map[string]Theme preserves each theme name's
	// exact case, which viper.GetStringMap does not. LoadThemeState separates
	// the user themes from the Themes menu, drops themes a higher-precedence
	// source shadows, and resolves the active theme, warning (rather than
	// failing) about entries that name no theme.
	themeState := src.LoadThemeState(*loadedConfig, configKeys, installedThemes)
	themes = themeState.Themes
	installedThemes = themeState.Installed
	availableThemes = themeState.AvailableThemes
	defaultThemeName = themeState.DefaultTheme
	theme = themeState.Active
	activeThemeName = themeState.ActiveName
}

// applyProfileDefaults fills in a default for every profile field the config
// file left empty, replacing the per-field SetDefault calls that the old
// viper.Sub-based profile loading used.
func applyProfileDefaults(p profile.Profile) profile.Profile {
	if p.Shell == "" {
		p.Shell = src.DEFAULT_SHELL
	}
	if p.WorkingDirectory == "" {
		p.WorkingDirectory = src.DEFAULT_WORKING_DIRECTORY
	}
	if p.Root == "" {
		p.Root = src.DEFAULT_ROOT
	}
	if p.Title == "" {
		p.Title = src.DEFAULT_TITLE
	}
	if p.Commands == nil {
		p.Commands = []string{}
	}
	return p
}
