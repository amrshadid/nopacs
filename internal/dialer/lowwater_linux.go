// SPDX-License-Identifier: Apache-2.0

//go:build linux

package dialer

import "syscall"

// tcpNotSentLowat is TCP_NOTSENT_LOWAT from <linux/tcp.h>, which the
// standard library's syscall package does not name; syscall.SetsockoptInt
// sets it without golang.org/x/sys.
const tcpNotSentLowat = 25

// setNotSentLowWater sets the socket fd's TCP_NOTSENT_LOWAT to n bytes.
func setNotSentLowWater(fd uintptr, n int) error {
	return syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpNotSentLowat, n) // #nosec G115 -- a socket descriptor fits an int.
}
