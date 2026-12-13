// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"

	"github.com/amrshadid/nopacs/internal/cli/contexts"
	"github.com/amrshadid/nopacs/internal/fault"
)

// packageLinksName is the folder, beside the contexts file, that holds the
// links of the download packages made through an assistant.
const packageLinksName = "package-links"

// packageCreate is the command that makes a download package and shows its
// links.
const packageCreate = "dataset package create"

// packageLinkFile makes the folder of package links, private to the person,
// and names a new file in it for one package's links. The name holds random
// bytes, never the tenant's or the package's name, so it says nothing to
// whoever lists the folder. The link is a secret that fetches the archive
// without a key (RFC 6750 2.3 keeps such secrets out of places that are
// logged or shared), so it goes to a file the assistant does not read, never
// into the conversation.
func (t *mcpTools) packageLinkFile() (string, error) {
	dir := t.a.linksDir
	if dir == "" {
		loc, err := contexts.Locate(t.a.env.Getenv)
		if err != nil {
			return "", err
		}
		dir = filepath.Join(filepath.Dir(loc.Path), packageLinksName)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fault.Wrap(fault.Internal, err, "cannot make the folder "+dir+" for package links: "+err.Error())
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fault.Wrap(fault.Internal, err, "cannot name a link file: "+err.Error())
	}
	return filepath.Join(dir, "links-"+hex.EncodeToString(b[:])+".txt"), nil
}

// packageLinkNext is what the answer to a made package tells the assistant
// to do: the person fetches the archive from the file, not the assistant.
const packageLinkNext = `The package is made. Its link is in the file named by linkFile, on the computer that runs this server, readable by its owner alone; it is not shown here and is a secret that fetches the archive without a key until the package ends or is revoked. Tell the person the file's path and the package's id, and that the archive is ready once its state is ready (dataset package show). Do not ask for the file's content.`
