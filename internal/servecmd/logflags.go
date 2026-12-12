// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/obs"
)

// logEnv names the variable of each log flag. A flag given on the command
// line wins over its variable. The names are written out, never built from
// the flag's name, so that a search for a variable finds the code that reads
// it.
var logEnv = map[string]string{
	"log-output":           "NOPACS_LOG_OUTPUT",
	"log-format":           "NOPACS_LOG_FORMAT",
	"log-level":            "NOPACS_LOG_LEVEL",
	"log-file":             "NOPACS_LOG_FILE",
	"log-file-max-size":    "NOPACS_LOG_FILE_MAX_SIZE",
	"log-file-keep":        "NOPACS_LOG_FILE_KEEP",
	"log-syslog-address":   "NOPACS_LOG_SYSLOG_ADDRESS",
	"log-syslog-transport": "NOPACS_LOG_SYSLOG_TRANSPORT",
	"log-syslog-ca":        "NOPACS_LOG_SYSLOG_CA",
	"log-syslog-facility":  "NOPACS_LOG_SYSLOG_FACILITY",
}

// Defaults of the log flags.
const (
	defaultLogOutput      = obs.DestStderr
	defaultLogFileMaxSize = 64
	defaultLogFileKeep    = 8
	defaultSyslogFacility = "local0"
	// logFileName is the file's name in <data-dir>/logs when --log-file is
	// not given.
	logFileName = "nopacs-server.log"
)

// addLogFlags registers the flags that say where the log goes and how it is
// written.
func addLogFlags(fl *pflag.FlagSet, f *serveFlags) {
	fl.StringVar(&f.logFormat, "log-format", string(obs.JSON), "json or text ("+logEnv["log-format"]+")")
	fl.StringVar(&f.logLevel, "log-level", "info", "debug, info, warn or error ("+logEnv["log-level"]+")")
	fl.StringVar(&f.logOutput, "log-output", defaultLogOutput, "where the log goes, a comma list of stderr, file and syslog ("+logEnv["log-output"]+")")
	fl.StringVar(&f.logFile, "log-file", "", "the log file, with file in --log-output; default <data-dir>/logs/"+logFileName+" ("+logEnv["log-file"]+")")
	fl.IntVar(&f.logFileMaxSize, "log-file-max-size", defaultLogFileMaxSize, "the size in MiB at which the log file is rotated ("+logEnv["log-file-max-size"]+")")
	fl.IntVar(&f.logFileKeep, "log-file-keep", defaultLogFileKeep, "how many rotated log files are kept, named .1 to .N ("+logEnv["log-file-keep"]+")")
	fl.StringVar(&f.logSyslogAddress, "log-syslog-address", "", "the syslog server, HOST:PORT, with syslog in --log-output; the port is 6514 for tls, 514 otherwise ("+logEnv["log-syslog-address"]+")")
	fl.StringVar(&f.logSyslogTransport, "log-syslog-transport", obs.SyslogTLS, "tls, tcp or udp ("+logEnv["log-syslog-transport"]+")")
	fl.StringVar(&f.logSyslogCA, "log-syslog-ca", "", "the PEM file of the authorities that signed the syslog server's certificate, instead of the system's ("+logEnv["log-syslog-ca"]+")")
	fl.StringVar(&f.logSyslogFacility, "log-syslog-facility", defaultSyslogFacility, "the syslog facility: kern, user, daemon, auth, authpriv, local0 to local7 and the others of RFC 5424 ("+logEnv["log-syslog-facility"]+")")
}

// applyLogEnv fills each log flag the command line left out from its
// variable, and records in f which flags were given either way, so a setting
// that no destination uses can be refused.
func applyLogEnv(cmd *cobra.Command, getenv func(string) string, f *serveFlags) error {
	f.logGiven = map[string]bool{}
	for name, env := range logEnv {
		fl := cmd.Flags().Lookup(name)
		if fl == nil {
			continue
		}
		if fl.Changed {
			f.logGiven[name] = true
			continue
		}
		v := getenv(env)
		if v == "" {
			continue
		}
		if err := cmd.Flags().Set(name, v); err != nil {
			return fault.New(fault.Invalid, fmt.Sprintf("%s=%q: %s", env, v, flagError(err)))
		}
		f.logGiven[name] = true
	}
	return nil
}

// flagError turns a flag parser's error into the sentence about the value.
func flagError(err error) string {
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 {
		return "not a whole number (" + msg[i+2:] + ")"
	}
	return msg
}

// logOutputs reads the destinations --log-output names.
func logOutputs(list string) ([]string, error) {
	var out []string
	for _, name := range strings.Split(list, ",") {
		name = strings.TrimSpace(name)
		switch name {
		case obs.DestStderr, obs.DestFile, obs.DestSyslog:
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
		case "":
			return nil, fault.New(fault.Invalid, "--log-output has an empty name in "+`"`+list+`"`+": give stderr, file or syslog, separated by commas")
		default:
			return nil, fault.New(fault.Invalid, fmt.Sprintf("--log-output %q is not stderr, file or syslog", name))
		}
	}
	return out, nil
}

// logConfig checks every log setting and returns what obs needs to open the
// destinations; stderr is the stream of the stderr destination. It opens
// nothing and names, for an invalid value, the flag and what is wrong with it.
func logConfig(f serveFlags, dir string, level slog.Level, stderr io.Writer) (obs.OutputConfig, error) {
	cfg := obs.OutputConfig{Format: obs.Format(f.logFormat), Level: level}
	if f.logFormat != string(obs.JSON) && f.logFormat != string(obs.Text) {
		return cfg, fault.New(fault.Invalid, "--log-format is json or text")
	}
	names, err := logOutputs(f.logOutput)
	if err != nil {
		return cfg, err
	}
	use := func(name string) bool { return slices.Contains(names, name) }
	// A setting for a destination that is not used is a mistake worth
	// stopping for: the person meant to log there.
	for _, g := range []struct{ dest, prefix string }{{obs.DestFile, "log-file"}, {obs.DestSyslog, "log-syslog"}} {
		if use(g.dest) {
			continue
		}
		for _, flag := range slices.Sorted(mapKeys(f.logGiven)) {
			if strings.HasPrefix(flag, g.prefix) {
				return cfg, fault.New(fault.Invalid, fmt.Sprintf("--%s is given but --log-output (%q) does not include %s", flag, f.logOutput, g.dest))
			}
		}
	}
	if use(obs.DestStderr) {
		cfg.Stderr = stderr
	}
	if use(obs.DestFile) {
		fc, err := fileConfig(f, dir)
		if err != nil {
			return cfg, err
		}
		cfg.File = &fc
	}
	if use(obs.DestSyslog) {
		sc, err := syslogConfig(f)
		if err != nil {
			return cfg, err
		}
		cfg.Syslog = &sc
	}
	return cfg, nil
}

// mapKeys returns the keys of m as a sequence for slices.Sorted.
func mapKeys(m map[string]bool) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// fileConfig checks the file's settings.
func fileConfig(f serveFlags, dir string) (obs.FileConfig, error) {
	if f.logFileMaxSize < 1 {
		return obs.FileConfig{}, fault.New(fault.Invalid, fmt.Sprintf("--log-file-max-size is a whole number of MiB, 1 or more; got %d", f.logFileMaxSize))
	}
	if f.logFileKeep < 0 {
		return obs.FileConfig{}, fault.New(fault.Invalid, fmt.Sprintf("--log-file-keep is a whole number, 0 or more; got %d", f.logFileKeep))
	}
	path := f.logFile
	if path == "" {
		path = filepath.Join(dir, "logs", logFileName)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return obs.FileConfig{}, fault.Wrap(fault.Invalid, err, "--log-file "+path+" is not a usable path")
	}
	return obs.FileConfig{Path: abs, MaxBytes: int64(f.logFileMaxSize) << 20, Keep: f.logFileKeep}, nil
}

// syslogConfig checks the syslog settings and reads the CA file.
func syslogConfig(f serveFlags) (obs.SyslogConfig, error) {
	var sc obs.SyslogConfig
	if strings.TrimSpace(f.logSyslogAddress) == "" {
		return sc, fault.New(fault.Invalid, "--log-syslog-address (HOST:PORT) is required with syslog in --log-output")
	}
	switch f.logSyslogTransport {
	case obs.SyslogTLS, obs.SyslogTCP, obs.SyslogUDP:
	default:
		return sc, fault.New(fault.Invalid, fmt.Sprintf("--log-syslog-transport %q is not tls, tcp or udp", f.logSyslogTransport))
	}
	facility, ok := obs.SyslogFacility(f.logSyslogFacility)
	if !ok {
		return sc, fault.New(fault.Invalid, fmt.Sprintf("--log-syslog-facility %q is not a syslog facility (kern, user, mail, daemon, auth, syslog, lpr, news, uucp, cron, authpriv, ftp, ntp, audit, alert, clock, local0 to local7)", f.logSyslogFacility))
	}
	sc = obs.SyslogConfig{Address: strings.TrimSpace(f.logSyslogAddress), Transport: f.logSyslogTransport, Facility: facility}
	if f.logSyslogCA != "" {
		if f.logSyslogTransport != obs.SyslogTLS {
			return sc, fault.New(fault.Invalid, "--log-syslog-ca is for --log-syslog-transport tls; "+f.logSyslogTransport+" has no certificate to check")
		}
		pool, err := obs.LoadRootCAs(f.logSyslogCA)
		if err != nil {
			return sc, fault.Wrap(fault.Invalid, err, "--log-syslog-ca")
		}
		sc.RootCAs = pool
	}
	return sc, nil
}
