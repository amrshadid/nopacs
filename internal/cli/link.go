// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"strconv"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// linkJSON is one link of "link --json".
type linkJSON struct {
	InstanceID string `json:"instanceId"`
	URL        string `json:"url"`
	Length     int64  `json:"length"`
	SHA256     string `json:"sha256"`
	Direct     bool   `json:"direct"`
}

// linksJSON is the document of "link --json".
type linksJSON struct {
	Links      []linkJSON `json:"links"`
	ExpireTime string     `json:"expireTime"`
}

// newLink builds "series link".
func (a *app) newLink() *cobra.Command {
	var instance, lifetime string
	cmd := &cobra.Command{
		Use:   "link <tenant> <patient>/<study>/<series> [--instance ID] [--lifetime 10m]",
		Short: "Make download links that fetch a series' files without a key, for a few minutes",
		Long: `Make a download link for each instance of a series, or for one instance
(--instance ID): a URL that any HTTP client fetches without a key, such as a
browser, curl or a pipeline's node, until it ends. A link ends after
--lifetime (at most the tenant's download.link-lifetime, 15 minutes by default
and never more; that setting when the flag is left out).

A fetch is checked as the key this command used: revoking that key, or
removing its grant, ends every link it made at once. A link fetches its one
instance and nothing else, as a reader; a masked key makes none for a series
archived as received. The local socket's caller holds no key to revoke, so
this command needs --server and a key.

Each link is printed whole: anyone who holds it fetches the file until it
ends, so hand it only to whom the fetch is meant for. The SHA-256 beside it is
what the fetched file must hash to. Needs the reader role on the tenant.`,
		Example: `  nopacs series link lab1 pat-3f9a/stu-81c2/ser-07d4
  nopacs series link lab1 pat-3f9a/stu-81c2/ser-07d4 --instance i-5b1e2c --lifetime 5m
  nopacs series link lab1 pat-3f9a/stu-81c2/ser-07d4 --json`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			id, ref := refID(args[1], "series"), []string{"", "", ""}
			var err error
			if id == "" {
				if ref, err = splitRef(args[1], 3, 3, "a series: use <patient>/<study>/<series>, or its id"); err != nil {
					return err
				}
			}
			if cmd.Flags().Changed("instance") && instance == "" {
				return fault.New(fault.Invalid, "--instance names an instance's id; it cannot be empty")
			}
			req := &v1.MakeLinksRequest{Tenant: args[0], PatientLabel: ref[0], StudyLabel: ref[1], SeriesLabel: ref[2], InstanceId: instance, PageSize: 1000,
				Id: id}
			if lifetime != "" {
				if req.Lifetime, err = parseDuration("lifetime", lifetime); err != nil {
					return err
				}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			base := c.Base()
			var earliest *timestamppb.Timestamp
			doc := linksJSON{Links: []linkJSON{}}
			for {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.MakeLinksResponse, error) {
					return c.Data.MakeLinks(ctx, req)
				})
				if err != nil {
					return err
				}
				// Each page is made when it is asked for, so the first ends
				// first: the links are said to end when the earliest does.
				if e := res.GetExpireTime(); earliest == nil || e.AsTime().Before(earliest.AsTime()) {
					earliest = e
				}
				doc.ExpireTime = a.when(earliest)
				for _, l := range res.GetLinks() {
					doc.Links = append(doc.Links, linkJSON{InstanceID: l.GetInstanceId(), URL: base + l.GetUrl(), Length: l.GetLength(), SHA256: l.GetSha256(), Direct: l.GetDirect()})
				}
				if res.GetNextPageToken() == "" {
					break
				}
				if res.GetNextPageToken() == req.GetPageToken() {
					return fault.New(fault.Internal, "the server answered the same page token twice")
				}
				req.PageToken = res.GetNextPageToken()
			}
			if a.opts.json {
				return a.write(func(w io.Writer) error { return output.JSONValue(w, doc) })
			}
			rows := make([][]string, 0, len(doc.Links))
			for _, l := range doc.Links {
				rows = append(rows, []string{l.InstanceID, output.Human(l.Length), l.SHA256, l.URL})
			}
			return a.write(func(w io.Writer) error {
				if err := output.Table(w, a.style(), []string{"INSTANCE", "SIZE", "SHA-256", "LINK"}, rows); err != nil {
					return err
				}
				_, err := io.WriteString(w, strconv.Itoa(len(rows))+" links, ending "+doc.ExpireTime+"\n")
				return err
			})
		}),
	}
	cmd.Flags().StringVar(&instance, "instance", "", "make the link of this instance only")
	cmd.Flags().StringVar(&lifetime, "lifetime", "", "how long the links live: a number and s, m, h, d or w, such as 5m (at most the tenant's download.link-lifetime)")
	return cmd
}
