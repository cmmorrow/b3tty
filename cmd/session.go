package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/cmmorrow/b3tty/src"
	"github.com/cmmorrow/b3tty/src/session"
	"github.com/spf13/cobra"
)

var sessionListJSON bool

// sessionCmd lists and ends sessions. With a server running it goes through
// the server's session API; with none, it reads the session registry and
// talks to the session hosts itself (src/session/ops.go).
var sessionCmd = &cobra.Command{
	Use:   "session",
	Short: "List and end terminal sessions",
	Long: `List and end b3tty's terminal sessions. With a b3tty server running, these
commands ask it; with none, they read the session registry in
~/.config/b3tty/sessions and talk to each session's host directly.`,
}

var sessionListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the running sessions",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		list, err := listSessions()
		if err != nil {
			cmdLog.Fatalf("%v", err)
		}
		if sessionListJSON {
			data, err := json.MarshalIndent(list, "", "  ")
			if err != nil {
				cmdLog.Fatalf("%v", err)
			}
			fmt.Println(string(data))
			return
		}
		if len(list) == 0 {
			fmt.Println("No sessions.")
			return
		}
		printSessionTable(list)
	},
}

var sessionKillCmd = &cobra.Command{
	Use:   "kill <id-or-nickname>",
	Short: "End a session",
	Long: `End a session, named by its id or nickname, and print its exit code when it
is known. With no server running, a host that doesn't answer is ended by
signal, and the registry file of a session whose host is already gone is
removed.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		ended, err := killSession(args[0])
		if err != nil {
			cmdLog.Fatalf("%v", err)
		}
		msg := sessionEndedMessage(ended)
		if !ended.Ended {
			cmdLog.Error(msg)
			os.Exit(1)
		}
		cmdLog.Info(msg)
	},
}

// serverDown reports whether err from requestRunningServer means no server
// is running: there is no lock file, or the server it names can't be
// reached and its process is gone (a crashed server's lock file). A server
// whose process is alive but doesn't answer is an error instead, since it
// may still be managing the sessions.
func serverDown(err error) bool {
	if errors.Is(err, errNoRunningServer) {
		return true
	}
	var status *errServerStatus
	if errors.As(err, &status) {
		return false
	}
	lock, lerr := src.ReadLockFile()
	return lerr == nil && (lock == nil || !lock.ServerAlive())
}

// listSessions lists the sessions through the running server, or the
// registry when there is none.
func listSessions() ([]session.JSON, error) {
	data, err := requestRunningServer(http.MethodGet, "/sessions", nil, 5*time.Second)
	if err == nil {
		var list []session.JSON
		if err := json.Unmarshal(data, &list); err != nil {
			return nil, fmt.Errorf("the server's session list: %w", err)
		}
		return list, nil
	}
	if !serverDown(err) {
		return nil, fmt.Errorf("couldn't ask the b3tty server: %w", err)
	}
	dir, err := src.SessionRegistryDir()
	if err != nil {
		return nil, err
	}
	list, skipped, err := session.ListRegistry(dir)
	for _, s := range skipped {
		cmdLog.Warnf("skipping %v", s)
	}
	return list, err
}

// killSession ends the session name names through the running server, or
// through its host when there is none.
func killSession(name string) (session.Ended, error) {
	path := "/sessions/" + url.PathEscape(name) + "?wait=1"
	data, err := requestRunningServer(http.MethodDelete, path, nil, session.KILL_WAIT+5*time.Second)
	if err == nil {
		var ended session.Ended
		if err := json.Unmarshal(data, &ended); err != nil {
			return ended, fmt.Errorf("the server's answer: %w", err)
		}
		return ended, nil
	}
	var status *errServerStatus
	if errors.As(err, &status) && status.Status == http.StatusNotFound && status.Reason != "" {
		return session.Ended{}, errors.New(status.Reason)
	}
	if !serverDown(err) {
		return session.Ended{}, fmt.Errorf("couldn't ask the b3tty server: %w", err)
	}
	dir, err := src.SessionRegistryDir()
	if err != nil {
		return session.Ended{}, err
	}
	ended, err := session.KillFromRegistry(dir, name)
	if errors.Is(err, session.ErrNotFound) {
		return ended, errors.New(strings.TrimPrefix(err.Error(), session.ErrNotFound.Error()+": "))
	}
	return ended, err
}

// sessionLabel is a session's id, with its nickname when it has one.
func sessionLabel(id, nickname string) string {
	if nickname == "" {
		return "session " + id
	}
	return fmt.Sprintf("session %s %q", id, nickname)
}

// sessionEndedMessage says how a kill went.
func sessionEndedMessage(e session.Ended) string {
	label := sessionLabel(e.ID, e.Nickname)
	switch {
	case !e.Ended:
		return label + " was told to end but hasn't yet"
	case e.AlreadyGone:
		return label + " had already ended (exit code unknown); removed its registry file"
	case e.ExitCode == nil:
		return label + " ended (exit code unknown)"
	case *e.ExitCode < 0:
		return label + " ended (killed by a signal)"
	}
	return fmt.Sprintf("%s ended (exit code %d)", label, *e.ExitCode)
}

// sessionStateLabel is a state as the session manager dialog words it.
func sessionStateLabel(s session.State) string {
	switch s {
	case session.StateNotResponding:
		return "not responding"
	case session.StateOldHost:
		return "older version"
	}
	return string(s)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func printSessionTable(list []session.JSON) {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNICKNAME\tMODE\tSTATE\tSIZE\tCREATED\tATTACHED")
	for _, s := range list {
		size := "-"
		if s.Cols > 0 && s.Rows > 0 {
			size = fmt.Sprintf("%dx%d", s.Cols, s.Rows)
		}
		created := "-"
		if !s.Created.IsZero() {
			created = s.Created.Local().Format("2006-01-02 15:04:05")
		}
		attached := "no"
		if s.Attached {
			attached = "yes"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.ID, orDash(s.Nickname), s.Mode, sessionStateLabel(s.State), size, created, attached)
	}
	_ = w.Flush()
}

func init() {
	rootCmd.AddCommand(sessionCmd)
	sessionCmd.AddCommand(sessionListCmd)
	sessionCmd.AddCommand(sessionKillCmd)
	sessionListCmd.Flags().BoolVar(&sessionListJSON, "json", false, "Print the sessions as JSON, as the session API lists them")
}
