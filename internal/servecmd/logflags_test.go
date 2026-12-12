// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"

	"github.com/amrshadid/nopacs/internal/obs"
)

// parsedFlags runs serve's flag parsing and variable reading over args and
// the given environment, as the command does before it serves.
func parsedFlags(t *testing.T, env map[string]string, args ...string) (serveFlags, error) {
	t.Helper()
	var f serveFlags
	getenv := func(k string) string { return env[k] }
	cmd := serveCommand(Options{Getenv: getenv}, &f)
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	return f, applyLogEnv(cmd, getenv, &f)
}

// TestEveryLogFlagHasItsVariable guards the table of variables: each --log-*
// flag has the variable of the same name in capitals, and the table holds no
// name of a flag that does not exist.
func TestEveryLogFlagHasItsVariable(t *testing.T) {
	cmd := serveCommand(Options{}, &serveFlags{})
	seen := map[string]bool{}
	cmd.Flags().VisitAll(func(fl *pflag.Flag) {
		if !strings.HasPrefix(fl.Name, "log-") {
			return
		}
		seen[fl.Name] = true
		want := "NOPACS_" + strings.ToUpper(strings.ReplaceAll(fl.Name, "-", "_"))
		if got := logEnv[fl.Name]; got != want {
			t.Errorf("--%s has variable %q, want %q", fl.Name, got, want)
		}
		if !strings.Contains(fl.Usage, want) {
			t.Errorf("--%s help does not name %s: %q", fl.Name, want, fl.Usage)
		}
	})
	for name := range logEnv {
		if !seen[name] {
			t.Errorf("the table names --%s, which is no flag", name)
		}
	}
}

// TestLogFlagBeatsItsVariable guards the order: a variable fills a flag the
// command line left out, and a flag given wins over its variable.
func TestLogFlagBeatsItsVariable(t *testing.T) {
	env := map[string]string{
		"NOPACS_LOG_OUTPUT":         "stderr,file",
		"NOPACS_LOG_FILE_MAX_SIZE":  "5",
		"NOPACS_LOG_FILE_KEEP":      "2",
		"NOPACS_LOG_FORMAT":         "text",
		"NOPACS_LOG_SYSLOG_ADDRESS": "logs.example.org",
	}
	f, err := parsedFlags(t, env, "--log-file-max-size", "7", "--log-format", "json")
	if err != nil {
		t.Fatal(err)
	}
	if f.logOutput != "stderr,file" || f.logFileKeep != 2 {
		t.Errorf("variables not read: output %q, keep %d", f.logOutput, f.logFileKeep)
	}
	if f.logFileMaxSize != 7 || f.logFormat != "json" {
		t.Errorf("flags lost to variables: size %d, format %q", f.logFileMaxSize, f.logFormat)
	}
	if f.logSyslogAddress != "logs.example.org" {
		t.Errorf("address = %q", f.logSyslogAddress)
	}
	if f.logGiven["log-output"] != "NOPACS_LOG_OUTPUT" || f.logGiven["log-file-max-size"] != "--log-file-max-size" || f.logGiven["log-file"] != "" {
		t.Errorf("given = %v", f.logGiven)
	}
	// Nothing set: the defaults.
	f, err = parsedFlags(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if f.logOutput != "stderr" || f.logFileMaxSize != 64 || f.logFileKeep != 8 || f.logSyslogTransport != "tls" || f.logSyslogFacility != "local0" || f.logFormat != "json" || f.logLevel != "info" {
		t.Errorf("defaults = %+v", f)
	}
}

// TestUnusedSettingNamesWhatWasGiven guards the refusal of a setting no
// destination uses: it names the variable when the value came from one.
func TestUnusedSettingNamesWhatWasGiven(t *testing.T) {
	_, err := logConfigFor(t, map[string]string{"NOPACS_LOG_FILE": "/tmp/x.log"})
	if err == nil || !strings.Contains(err.Error(), "NOPACS_LOG_FILE is given but --log-output") {
		t.Errorf("error = %v, want the variable named", err)
	}
}

// TestInvalidLogVariableNamesItself guards a mistyped variable: the refusal
// names the variable and its value.
func TestInvalidLogVariableNamesItself(t *testing.T) {
	_, err := parsedFlags(t, map[string]string{"NOPACS_LOG_FILE_KEEP": "many"})
	if err == nil || !strings.Contains(err.Error(), `NOPACS_LOG_FILE_KEEP="many"`) {
		t.Errorf("error = %v, want one naming the variable and its value", err)
	}
}

// logConfigFor reads the flags and builds the configuration.
func logConfigFor(t *testing.T, env map[string]string, args ...string) (obs.OutputConfig, error) {
	t.Helper()
	f, err := parsedFlags(t, env, args...)
	if err != nil {
		t.Fatal(err)
	}
	return logConfig(f, "/data", slog.LevelInfo, &bytes.Buffer{})
}

// TestLogConfigRefusesWithTheExactReason guards every refusal: the text names
// the flag and what is wrong.
func TestLogConfigRefusesWithTheExactReason(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"unknown destination", []string{"--log-output", "stderr,tape"}, `--log-output "tape" is not stderr, file or syslog`},
		{"empty destination", []string{"--log-output", "stderr,,file"}, "--log-output has an empty name"},
		{"size zero", []string{"--log-output", "file", "--log-file-max-size", "0"}, "--log-file-max-size is a whole number of MiB, 1 or more; got 0"},
		{"keep negative", []string{"--log-output", "file", "--log-file-keep", "-1"}, "--log-file-keep is a whole number, 0 or more; got -1"},
		{"syslog without address", []string{"--log-output", "syslog"}, "--log-syslog-address (HOST:PORT) is required"},
		{"bad transport", []string{"--log-output", "syslog", "--log-syslog-address", "h", "--log-syslog-transport", "smtp"}, `--log-syslog-transport "smtp" is not tls, tcp or udp`},
		{"bad facility", []string{"--log-output", "syslog", "--log-syslog-address", "h", "--log-syslog-facility", "local9"}, `--log-syslog-facility "local9" is not a syslog facility`},
		{"missing CA", []string{"--log-output", "syslog", "--log-syslog-address", "h", "--log-syslog-ca", "/nonexistent/ca.pem"}, "--log-syslog-ca"},
		{"CA with udp", []string{"--log-output", "syslog", "--log-syslog-address", "h", "--log-syslog-transport", "udp", "--log-syslog-ca", "x.pem"}, "--log-syslog-ca is for --log-syslog-transport tls"},
		{"file setting without file", []string{"--log-file", "/tmp/x.log"}, `--log-file is given but --log-output ("stderr") does not include file`},
		{"syslog setting without syslog", []string{"--log-syslog-transport", "tcp"}, "--log-syslog-transport is given but --log-output"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := logConfigFor(t, nil, c.args...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error = %v, want one containing %q", err, c.want)
			}
		})
	}
}

// TestLogConfigDefaultsAndPaths guards what a valid setting becomes: the
// file's default place in the data directory, its bounds in bytes, and the
// destinations.
func TestLogConfigDefaultsAndPaths(t *testing.T) {
	cfg, err := logConfigFor(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Stderr == nil || cfg.File != nil || cfg.Syslog != nil {
		t.Errorf("default config = %+v, want standard error alone", cfg)
	}
	cfg, err = logConfigFor(t, map[string]string{"NOPACS_LOG_OUTPUT": "file,syslog", "NOPACS_LOG_SYSLOG_ADDRESS": "logs.example.org", "NOPACS_LOG_SYSLOG_FACILITY": "daemon"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Stderr != nil {
		t.Error("standard error was not asked for")
	}
	// The data directory is made absolute, which on Windows adds the drive.
	want, err := filepath.Abs(filepath.Join("/data", "logs", "nopacs-server.log"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.File == nil || cfg.File.Path != want || cfg.File.MaxBytes != 64<<20 || cfg.File.Keep != 8 {
		t.Errorf("file = %+v, want %s, 64 MiB, 8", cfg.File, want)
	}
	if cfg.Syslog == nil || cfg.Syslog.Address != "logs.example.org" || cfg.Syslog.Transport != "tls" || cfg.Syslog.Facility != 3 {
		t.Errorf("syslog = %+v", cfg.Syslog)
	}
}

// TestServeRefusesBadLogSettingsBeforeAnything guards the start: a wrong log
// setting ends the command with its reason and exit status, before the data
// directory is looked at.
func TestServeRefusesBadLogSettingsBeforeAnything(t *testing.T) {
	dir := t.TempDir()
	var errb bytes.Buffer
	code := Run(context.Background(), []string{"serve", "--data-dir", dir, "--log-output", "tape"}, Env{Stderr: &errb})
	if code != 2 || !strings.Contains(errb.String(), `--log-output "tape" is not stderr, file or syslog`) {
		t.Errorf("exit %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	code = Run(context.Background(), []string{"serve", "--data-dir", dir}, Env{Stderr: &errb, Getenv: func(k string) string {
		if k == "NOPACS_LOG_LEVEL" {
			return "loud"
		}
		return ""
	}})
	if code == 0 || !strings.Contains(errb.String(), "--log-level is debug, info, warn or error") {
		t.Errorf("exit %d, stderr %q", code, errb.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "logs")); err == nil {
		t.Error("a refused start made the log folder")
	}
}
