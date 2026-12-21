// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newStudyLinks builds "study link".
func (a *app) newStudyLinks() *cobra.Command {
	return group("link", "Open one study in an outside DICOMweb viewer, until the link ends",
		`A study link lets a DICOMweb viewer outside your platform read one study of a
tenant, read-only, until the link expires or is revoked. A platform built on
nopacs makes it with its own key, after checking its own permissions, and gives
it to its user's viewer: the platform's key, which reads the whole tenant,
never reaches a browser.

How it differs from the other links. A download link ("series link") is one
instance for a few minutes, and a download package ("dataset package") is a set
frozen as one archive: both are for fetching files. A study link is a DICOMweb
service that holds one study, for a viewer that searches it and reads its
frames, and the study is live: a series that arrives later is seen too.

Links are off until an admin of the tenant turns them on:
"setting set study-link.enabled true --tenant <tenant>". Set to false it stops
every open link at once; those that have not expired open again when it is
turned on.

A viewer uses it in one of two ways: the link itself as its DICOMweb root, with
no header; or the tenant's own root, with the token as "Authorization: Bearer".
A viewer served from another address needs that address in the setting
api.cors-origins.

The link reads as the key that made it and never more, and ends with that key.
It is printed once, when it is made: only its SHA-256 is kept. "show" and
"list" say where a link stands; "revoke" ends it now. Each needs the reader
role on the tenant: a key sees the links it made, an admin all.`,
		a.newStudyLinkCreate(), a.newStudyLinkShow(), a.newStudyLinkList(), a.newStudyLinkRevoke())
}

// studyLinkFlags are the flags of "study link create".
type studyLinkFlags struct {
	uid, lifetime, description, linkFile string
	confirmFlags
}

// request reads the flags and arguments into the request that makes a link.
func (f *studyLinkFlags) request(args []string) (*v1.CreateStudyLinkRequest, error) {
	req := &v1.CreateStudyLinkRequest{Tenant: args[0], StudyUid: f.uid, Description: f.description}
	if (len(args) == 2) == (f.uid != "") {
		return nil, fault.New(fault.Invalid, "name the one study the link opens: <patient>/<study> after the tenant, or --study-uid")
	}
	if len(args) == 2 {
		patient, study, err := studyPath(args[1])
		if err != nil {
			return nil, err
		}
		req.Study = patient + "/" + study
	}
	if f.lifetime != "" {
		var err error
		if req.Lifetime, err = parseDuration("lifetime", f.lifetime); err != nil {
			return nil, err
		}
	}
	return req, nil
}

// newStudyLinkCreate builds "study link create".
func (a *app) newStudyLinkCreate() *cobra.Command {
	var f studyLinkFlags
	cmd := &cobra.Command{
		Use:   "create <tenant> (<patient>/<study> | --study-uid UID) [--lifetime 2d] [--description TEXT] [--link-file FILE] [--yes | --dry-run]",
		Short: "Make a link that opens one study in a DICOMweb viewer, and print it, once",
		Long: `Make a study link: whoever holds it reads that one study over DICOMweb (its
searches, metadata, instances, frames, rendered pictures and bulk data) and
nothing else of the tenant, until it expires (--lifetime, at most the tenant's
study-link.lifetime) or is revoked ("study link revoke").

The study is named by its labels, <patient>/<study>, or by the Study Instance
UID the archive holds it under (--study-uid). The link keeps the study, not its
labels: a relabel or a move keeps the link, a deleted study is answered as not
found, and a series that arrives later is seen.

It prints two ways to open the study, for the same token: the link, a DICOMweb
root that needs no header, and the tenant's root with the token to send as
"Authorization: Bearer". Both are shown only now. Hand them only to whom the
study is meant for: whoever holds either reads it. --link-file writes them to a
new private file instead of the terminal.

A terminal asks you to type the tenant's name first; --yes skips the question
and --dry-run says what would happen and sends nothing. The link belongs to the
key that makes it and ends with it, so the local socket's caller, which holds no
key, makes none: use --server and a key. A masked key's link shows only what
that key may see. Needs the reader role on the tenant, and the tenant's setting
study-link.enabled, which is false until an admin of the tenant sets it.`,
		Example: `  nopacs study link create lab1 pat-3f9a/stu-81c2 --lifetime 2d --description "second opinion"
  nopacs study link create lab1 --study-uid 2.25.1234567890 --yes --json
  nopacs study link create lab1 pat-3f9a/stu-81c2 --yes --link-file viewer-link.txt
  curl -fsS "$LINK/studies"      # the printed link, as a viewer asks it`,
		Args: rangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			req, err := f.request(args)
			if err != nil {
				return err
			}
			study, life := req.GetStudy(), "the tenant's study-link.lifetime"
			if study == "" {
				study = req.GetStudyUid()
			}
			if f.lifetime != "" {
				life = f.lifetime
			}
			effect := "make a link that lets whoever holds it read the study " + output.Clean(study) + " of " + output.Clean(args[0]) + " for " + output.Clean(life)
			if f.dryRun {
				return a.studyLinkDryRun(ctx, cmd, args[0], effect)
			}
			if ok, err := a.gate(f.confirmFlags, "the name of tenant", args[0], "made", effect); err != nil || !ok {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			// The file is made before the link, so a path that cannot be
			// written is found while there is no link to lose.
			var lf *os.File
			if f.linkFile != "" {
				if lf, err = newPrivateFile(f.linkFile); err != nil {
					return err
				}
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreateStudyLinkResponse, error) {
				return c.StudyLinks.CreateStudyLink(ctx, req)
			})
			if err != nil {
				if lf != nil {
					_ = lf.Close()
					_ = os.Remove(f.linkFile)
				}
				return err
			}
			return a.writeStudyLink(c.Base(), args[0], f.linkFile, lf, res)
		}),
	}
	setFieldFlags(cmd, "", fieldFlags{"study_uid": {"study-uid"}})
	fl := cmd.Flags()
	fl.StringVar(&f.uid, "study-uid", "", "the study by its Study Instance UID as the archive holds it, instead of <patient>/<study>")
	fl.StringVar(&f.lifetime, "lifetime", "", "how long the link lives, such as 12h or 7d (from 1m to the tenant's study-link.lifetime; default that setting)")
	fl.StringVar(&f.description, "description", "", "what the link is for, in words that hold no patient's name (at most 256 bytes)")
	fl.StringVar(&f.linkFile, "link-file", "", "write the link and its token to this new file (private to you, never overwritten) and print only where it is")
	f.add(cmd)
	return cmd
}

// studyLinkOffNote is what a dry run says when the tenant's setting keeps
// links off: the server refuses the real run for it, so the run would too.
func studyLinkOffNote(tenant string) string {
	return "study links are off for " + output.Clean(tenant) + " (study-link.enabled is false); turn them on with: nopacs setting set study-link.enabled true --tenant " + word(tenant)
}

// studyLinkDryRunJSON is the document of "study link create --dry-run --json".
type studyLinkDryRunJSON struct {
	DryRun       bool   `json:"dryRun"`
	WouldSucceed bool   `json:"wouldSucceed"`
	Effect       string `json:"effect"`
	// Refusal is why the real run would be refused, when it would.
	Refusal string `json:"refusal,omitempty"`
}

// studyLinkDryRun answers "study link create --dry-run". It reads the
// tenant's study-link.enabled, which the server checks before it makes a
// link, so a dry run does not promise a link the real run is refused. The
// read is best effort: a key that may not read settings, or a server that
// does not answer, leaves the server to decide, as the real run does. The
// exit stays 0, since a dry run is a question and nothing was sent to make
// a link.
func (a *app) studyLinkDryRun(ctx context.Context, cmd *cobra.Command, tenant, effect string) error {
	refusal := ""
	if c, closeClient, err := a.open(cmd); err == nil {
		res, gerr := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetSettingResponse, error) {
			return c.Settings.GetSetting(ctx, &v1.GetSettingRequest{Name: "study-link.enabled", Scope: optionalScope(tenant)})
		})
		closeClient()
		if gerr == nil && res.GetSetting().GetValue() != "true" {
			refusal = studyLinkOffNote(tenant)
		}
	}
	if a.opts.json {
		return a.write(func(w io.Writer) error {
			return output.JSONValue(w, studyLinkDryRunJSON{DryRun: true, WouldSucceed: refusal == "", Effect: effect, Refusal: refusal})
		})
	}
	return a.write(func(w io.Writer) error {
		if refusal != "" {
			_, err := fmt.Fprintf(w, "dry run: this would be refused, so no link would be made: %s; nothing was sent\n", refusal)
			return err
		}
		_, err := fmt.Fprintf(w, "dry run: this would %s; nothing was sent\n", output.Clean(effect))
		return err
	})
}

// madeStudyLinkJSON is the document of "study link create --json": the link
// and both ways to use it, shown this once, or the file that holds them.
type madeStudyLinkJSON struct {
	Tenant     string `json:"tenant"`
	ID         string `json:"id"`
	Study      string `json:"study"`
	StudyUID   string `json:"studyUid"`
	ExpireTime string `json:"expireTime"`
	// URL is the DICOMweb root that holds the token.
	URL string `json:"url,omitempty"`
	// TenantURL is the DICOMweb root that takes Token as a bearer header.
	TenantURL string `json:"tenantUrl"`
	Token     string `json:"token,omitempty"`
	LinkFile  string `json:"linkFile,omitempty"`
}

// writeStudyLink writes the link made, the one time it is shown.
func (a *app) writeStudyLink(base, tenant, linkFile string, lf *os.File, res *v1.CreateStudyLinkResponse) error {
	l := res.GetLink()
	doc := madeStudyLinkJSON{Tenant: tenant, ID: l.GetId(), Study: l.GetStudy(), StudyUID: l.GetStudyUid(), ExpireTime: a.when(l.GetExpireTime()),
		URL: base + res.GetLinkPath(), TenantURL: base + res.GetTenantPath(), Token: res.GetToken()}
	if lf != nil {
		_, err := fmt.Fprintf(lf, "study %s\nlink %s\ntenant-root %s\ntoken %s\nends %s\n", doc.StudyUID, doc.URL, doc.TenantURL, doc.Token, doc.ExpireTime)
		if cerr := lf.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fault.Wrap(fault.Internal, err, "the study link "+output.Clean(doc.ID)+" is made, but it could not be written to "+output.Clean(linkFile)+": "+err.Error()+"; revoke it and make another")
		}
		doc.LinkFile, doc.URL, doc.Token = linkFile, "", ""
	}
	if a.opts.json {
		return a.write(func(w io.Writer) error { return output.JSONValue(w, doc) })
	}
	return a.write(func(w io.Writer) error {
		if _, err := fmt.Fprintf(w, "made study link %s: it opens %s, and ends %s\n", output.Clean(doc.ID), output.Clean(doc.Study), doc.ExpireTime); err != nil {
			return err
		}
		pairs := []output.Pair{{Label: "Study UID", Value: output.Clean(doc.StudyUID)}}
		if doc.LinkFile != "" {
			pairs = append(pairs, output.Pair{Label: "Link", Value: "in " + output.Clean(doc.LinkFile)})
		} else {
			pairs = append(pairs, output.Pair{Label: "Link", Value: doc.URL},
				output.Pair{Label: "Or the root", Value: doc.TenantURL},
				output.Pair{Label: "with the token", Value: doc.Token})
		}
		if err := output.Details(w, a.style(), pairs); err != nil {
			return err
		}
		_, err := io.WriteString(w, "The link is a viewer's DICOMweb root. It is shown only now: the archive keeps its SHA-256, not the link. Whoever holds it reads the study until it ends or is revoked: hand it only to whom the study is meant for.\n")
		return err
	})
}

// newStudyLinkShow builds "study link show".
func (a *app) newStudyLinkShow() *cobra.Command {
	return &cobra.Command{
		Use:   "show <tenant> <id>",
		Short: "Show one study link: the study it opens now, where it stands and when it ends",
		Long: `Show one study link: whether it is open, revoked or expired, the study it opens
by the labels it has now, its times, the key that made it and what it is for. It
never shows the link, which was printed once when it was made. An open link is
refused all the same while the key that made it may not read the tenant.

A key sees the links it made; an admin on the tenant sees every link. A link is
kept for a day after its end. Needs the reader role on the tenant.`,
		Example: `  nopacs study link show lab1 fcb5nds3t42rpjbgvntoteday4
  nopacs study link show lab1 fcb5nds3t42rpjbgvntoteday4 --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetStudyLinkResponse, error) {
				return c.StudyLinks.GetStudyLink(ctx, &v1.GetStudyLinkRequest{Tenant: args[0], Id: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return output.Details(w, a.style(), a.studyLinkDetails(res.GetLink())) })
		}),
	}
}

// studyLinkDetails lists one link as labeled values.
func (a *app) studyLinkDetails(l *v1.StudyLink) []output.Pair {
	pairs := []output.Pair{
		{Label: "ID", Value: output.Clean(l.GetId())},
		{Label: "Status", Value: output.StudyLinkState(l.GetState()) + ": " + output.StudyLinkStateNote(l)},
		{Label: "Study", Value: output.Dash(output.Clean(l.GetStudy()))},
		{Label: "Study UID", Value: output.Dash(output.Clean(l.GetStudyUid()))},
		{Label: "Made", Value: a.when(l.GetCreateTime())},
		{Label: "Ends", Value: a.when(l.GetExpireTime())},
		{Label: "Made by", Value: output.Maker(output.Clean(l.GetKeyId()))},
		{Label: "Description", Value: output.Dash(output.Clean(l.GetDescription()))},
	}
	if l.GetMasked() {
		pairs = append(pairs, output.Pair{Label: "Masked", Value: "made by a masked key: shows only what that key may see"})
	}
	if l.GetRevokeTime() != nil {
		pairs = append(pairs, output.Pair{Label: "Revoked", Value: a.when(l.GetRevokeTime())})
	}
	return pairs
}

// newStudyLinkList builds "study link list".
func (a *app) newStudyLinkList() *cobra.Command {
	var key string
	var ended bool
	var l listFlags
	cmd := &cobra.Command{
		Use:   "list <tenant> [<patient>/<study>] [--key-id KEY_ID] [--ended]",
		Short: "List a tenant's study links, newest first",
		Long: `List the study links the caller may see, newest first: a key sees the links it
made, an admin on the tenant every link (--key-id narrows to one key's). Naming
a study lists its links only: who may read it from outside now. A link revoked
or expired is left out unless --ended is given, and is kept for a day after its
end. Needs the reader role on the tenant.`,
		Example: `  nopacs study link list lab1
  nopacs study link list lab1 pat-3f9a/stu-81c2
  nopacs study link list lab1 --ended --key-id k_4f8a21`,
		Args: rangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			study := ""
			if len(args) == 2 {
				p, s, err := studyPath(args[1])
				if err != nil {
					return err
				}
				study = p + "/" + s
			}
			if key != "" {
				if err := output.CheckKeyID(key); err != nil {
					return err
				}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			links, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.StudyLink, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListStudyLinksResponse, error) {
					return c.StudyLinks.ListStudyLinks(ctx, &v1.ListStudyLinksRequest{Tenant: args[0], KeyId: key, Study: study, IncludeEnded: ended, PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetLinks(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOutAs(a, "links", "no study link", links, more, func() error {
				rows := make([][]string, 0, len(links))
				for _, s := range links {
					rows = append(rows, []string{output.Clean(s.GetId()), output.StudyLinkState(s.GetState()), output.Dash(output.Clean(s.GetStudy())), a.when(s.GetExpireTime()),
						output.Maker(output.Clean(s.GetKeyId())), output.Dash(output.Clean(s.GetDescription()))})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"ID", "STATUS", "STUDY", "ENDS", "MADE BY", "DESCRIPTION"}, rows)
				})
			})
		}),
	}
	cmd.Flags().StringVar(&key, "key-id", "", "only the links this key (its id) made; an admin may name any key, another caller only its own")
	cmd.Flags().BoolVar(&ended, "ended", false, "list links revoked or expired too")
	l.add(cmd)
	return cmd
}

// newStudyLinkRevoke builds "study link revoke".
func (a *app) newStudyLinkRevoke() *cobra.Command {
	var f confirmFlags
	cmd := &cobra.Command{
		Use:   "revoke <tenant> <id> [--yes | --dry-run]",
		Short: "End a study link now",
		Long: `Revoke a study link: the viewer's next request is refused, and an answer in
progress is cut within seconds. It cannot be undone: make a new link for whoever
should go on. Revoking a revoked link changes nothing. What the viewer has
fetched already stays with it.

A key revokes the links it made; an admin on the tenant, any. Revoking the key
("key revoke") ends every link it made. A terminal asks you to type the link's
id again; --yes skips the question and --dry-run says what would happen and
sends nothing. Needs the reader role on the tenant.`,
		Example: `  nopacs study link revoke lab1 fcb5nds3t42rpjbgvntoteday4
  nopacs study link revoke lab1 fcb5nds3t42rpjbgvntoteday4 --yes`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if ok, err := a.gate(f, "the id", args[1], "revoked", "end the study link "+output.Clean(args[1])+" now: its viewer reads the study no more"); err != nil || !ok {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RevokeStudyLinkResponse, error) {
				return c.StudyLinks.RevokeStudyLink(ctx, &v1.RevokeStudyLinkRequest{Tenant: args[0], Id: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "revoked study link %s at %s: its viewer reads the study no more\n", output.Clean(res.GetLink().GetId()), a.when(res.GetLink().GetRevokeTime()))
				return err
			})
		}),
	}
	f.add(cmd)
	return cmd
}
