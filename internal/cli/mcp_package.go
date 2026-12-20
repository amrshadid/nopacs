// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/amrshadid/nopacs/internal/cli/contexts"
	"github.com/amrshadid/nopacs/internal/fault"
)

// packageLinksName is the folder, beside the contexts file, that holds the
// links of the download packages and the study links made through an
// assistant.
const packageLinksName = "package-links"

// packageLinkFile makes the folder of package links, private to the person,
// and names a new file in it for one package's links, or one study link. The
// name holds random bytes, never the tenant's or the package's name, so it
// says nothing to whoever lists the folder. The link is a secret that opens
// archived data without a key (RFC 6750 2.3 keeps such secrets out of places
// that are logged or shared), so it goes to a file the assistant does not
// read, never into the conversation.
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
	if err := privateFolder(dir); err != nil {
		return "", err
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fault.Wrap(fault.Internal, err, "cannot name a link file: "+err.Error())
	}
	return filepath.Join(dir, "links-"+hex.EncodeToString(b[:])+".txt"), nil
}

// privateFolder refuses a folder of package links that already existed
// open to others: MkdirAll keeps the mode of a folder it did not make, and
// a link file in a folder others can list or write is a link they can find,
// swap or remove. The folder must be the person's own, a real folder (not a
// symbolic link that sends the files elsewhere), and closed to the group
// and to others. Windows keeps no such mode bits, and its folders under the
// person's profile carry an access list of their own, so the mode is not
// asked there.
func privateFolder(dir string) error {
	st, err := os.Lstat(dir)
	if err != nil {
		return fault.Wrap(fault.Internal, err, "cannot read the folder "+dir+" for package links: "+err.Error())
	}
	if !st.IsDir() {
		return fault.New(fault.Precondition, "the folder for package links "+dir+" is not a folder (a symbolic link or a file): make it a folder of your own")
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	if !ownedByCaller(st) {
		return fault.New(fault.Precondition, "the folder for package links "+dir+" belongs to another user: links are written only to a folder of your own")
	}
	if st.Mode().Perm()&0o077 != 0 {
		return fault.New(fault.Precondition, fmt.Sprintf("the folder for package links %s can be read or written by others (mode %#o): run chmod 700 %s, then ask again", dir, st.Mode().Perm(), dir))
	}
	return nil
}

// linkNext is, for each command that makes a link and shows it once, what the
// answer to it made tells the assistant to do: the person takes the link from
// the file, not the assistant. A command in it is run with --link-file, so
// its link is never in its output.
var linkNext = map[string]string{
	"dataset package create": `The package is made. Its link is in the file named by linkFile, on the computer that runs this server, readable by its owner alone; it is not shown here and is a secret that fetches the archive without a key until the package ends or is revoked. Tell the person the file's path and the package's id, and that the archive is ready once its state is ready (dataset package show). Do not ask for the file's content.`,
	"study link create":      `The study link is made. It is in the file named by linkFile, on the computer that runs this server, readable by its owner alone; it is not shown here and is a secret that reads the study without a key until the link ends or is revoked. Tell the person the file's path, the link's id and when it ends, and that the link in the file is the DICOMweb root to give the viewer. Do not ask for the file's content.`,
}
