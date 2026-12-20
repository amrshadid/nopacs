// SPDX-License-Identifier: Apache-2.0

package checkedread

import (
	"strconv"

	"github.com/amrshadid/nopacs/internal/fault"
)

// The names the reads by study links are counted under beside their own,
// "link/ID": those of every link of a key, and those of every link. No
// owner's name has their form.
const (
	linksOfKey = "links/"
	allLinks   = "links"
)

// LinkBounds returns the bounds of the reads by study links under a caller's
// and the server's: one link holds open at most half of what a caller does,
// the links of one key together a quarter of what the server does, and all
// links half of it, each at least one. A link's holder is a person outside:
// however many open it, the keys keep at least half of the server.
func LinkBounds(perCaller, perServer int) (perLink, perKey, links int) {
	links = max(perServer/2, 1)
	perKey = max(perServer/4, 1)
	perLink = min(max(perCaller/2, 1), perKey)
	return perLink, perKey, links
}

// TakeLink is Take for a read by a study link, the id of it and of the key
// that made it given. The read is counted under the link and never under the
// key, so a link's holder takes nothing of what the key reads with, and under
// LinkBounds.
func (o *Slots) TakeLink(link, key string) (func(), error) {
	perCaller, perServer := o.bounds()
	perLink, perKey, links := LinkBounds(perCaller, perServer)
	o.mu.Lock()
	defer o.mu.Unlock()
	own, group := "link/"+link, linksOfKey+key
	switch {
	case o.total >= perServer:
		return nil, serverFull()
	case o.byOwner[own] >= perLink:
		return nil, fault.New(fault.Exhausted, "the link holds "+strconv.Itoa(perLink)+" reads open already; end one first")
	case o.byOwner[group] >= perKey, o.byOwner[allLinks] >= links:
		return nil, fault.New(fault.Exhausted, "the study links hold as many reads open as the server serves them at once; try again later")
	}
	return o.hold(own, group, allLinks), nil
}
