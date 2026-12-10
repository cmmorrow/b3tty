package session

import (
	"os"
	"strconv"
	"strings"
)

// processArgs returns pid's argv from /proc/<pid>/cmdline.
func processArgs(pid int) ([]string, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00"), nil
}
