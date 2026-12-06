package src

const DEFAULT_TITLE = "b3tty"
const DEFAULT_ROOT = "/"
const DEFAULT_WORKING_DIRECTORY = "$HOME"
const DEFAULT_SHELL = "$SHELL"
const DEFAULT_URI = "localhost"
const DEFAULT_ROWS = 24
const DEFAULT_COLS = 80
const DEFAULT_AUTO_RESIZE = true
const DEFAULT_FONT_FAMILY = ""
const DEFAULT_FONT_SIZE = 14

// DEFAULT_LIGATURES leaves font ligatures off until the user turns them on
// (terminal.ligatures); when on, they appear whenever the font has them.
const DEFAULT_LIGATURES = false

// DEFAULT_TRANSLUCENT_SHADES leaves the shade characters ░▒▓ to the font
// (usually dithered) until the user turns on terminal.translucent-shades.
const DEFAULT_TRANSLUCENT_SHADES = false

// The values of terminal.default-session: the kind of session a tab opens
// when its URL names none. Quick keeps the behavior from before sessions
// could persist.
const SESSION_MODE_QUICK = "quick"
const SESSION_MODE_PERSISTENT = "persistent"
const DEFAULT_SESSION_MODE = SESSION_MODE_QUICK
const DEFAULT_PROFILE_NAME = "default"
const DEFAULT_SHOW_MENUBAR = "hover"
const SHOW_MENUBAR_HOVER = "hover"
const SHOW_MENUBAR_VISIBLE = "visible"
const SHOW_MENUBAR_DISABLE = "disable"
const BUFFER_SIZE = 4096

// DEFAULT_REPLAY_BUFFER_SIZE caps a persistent session's replay buffer, in bytes.
const DEFAULT_REPLAY_BUFFER_SIZE = 1 << 20
const MAX_REQUEST_BODY_SIZE = 4096
const TOKEN_LENGTH = 24
const CONFIG_FILE_NAME = "conf.yaml"
const LOCK_FILE_NAME = "b3tty.lock"
const DOT_CONFIG_PATH = ".config"
const B3TTY_CONFIG_PATH = "b3tty"
const THEME_PACKAGE_EXT = ".b3theme"
const THEME_PACKAGE_SCHEMA_VERSION = 1
const THEME_PACKAGE_KIND = "theme"
const MAX_THEME_PACKAGE_SIZE = 20 << 20
const MAX_THEME_PACKAGE_ENTRIES = 4
const MAX_THEME_NAME_LENGTH = 64
const PLUGINS_DIR_NAME = "plugins"
const BACKGROUNDS_DIR_NAME = "backgrounds"
