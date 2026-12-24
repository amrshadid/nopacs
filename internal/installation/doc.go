// SPDX-License-Identifier: Apache-2.0

// Package installation is the data directory of an installation: where its
// files and private directories are, the id that ties the directory to its
// master database, the lock that lets one server at a time use it, and the
// check that a key file is the installation's own.
//
// It is a package of its own, and not part of the HTTP server, because
// backup, key rotation and the commands that run the server all need an
// installation's directory without the listeners, the limits and the request
// path of the server. It imports neither the server nor the handlers, so a
// package that only reads or locks a data directory does not link them.
//
// # Paths and private directories
//
// RunDir, TLSDir and SocketPath name the places inside a data directory.
// EnsurePrivateDir makes a directory that no other user can enter (mode 0700
// owned by the user on Unix; a protected access list on Windows), because a
// directory another user can reach could let that user swap the local socket
// or the lock for their own.
//
// # One server per data directory
//
// TakeLock takes an operating system file lock (flock on Linux and macOS, an
// exclusive open on Windows) on <data-dir>/run/serve.lock and refuses a
// second holder, naming the first one's process. The system drops the lock
// when the process ends however it ends, so a kill with signal 9 leaves
// nothing stale.
//
// # The installation's identity
//
// Init writes a random id into the data directory (IDFileName) and into the
// master's settings store (InstallationIDSetting), and serve refuses a master
// that does not hold the same id, before migrating anything, so a mistyped
// master address cannot start a server on an empty or foreign master. The
// id's name is under settings.ReservedPrefix, which no setting of the
// server's list may use, so the settings service neither lists, reads nor
// changes it.
//
// # The key check
//
// Init also writes a key check beside the id (KeyCheckSetting): the id sealed
// with the installation's key file. Serve opens it with the key file it was
// given, after the identity and before it migrates, opens a tenant or
// listens, and refuses to start when it does not open (MessageWrongKeyFile)
// or is missing (MessageNoKeyCheck). A server running with another key file
// would seal a new tenant's address with the wrong key, leaving an
// installation that no one key file can open. The check opens with any key
// file that still holds the version that sealed it, so adding a newer
// version for rotation does not refuse a start.
package installation
