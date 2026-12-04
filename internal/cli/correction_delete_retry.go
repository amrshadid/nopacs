// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"regexp"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// staleTokenRE matches the server's refusal of a delete whose confirm token is
// not the one a preview of the same data would give now.
var staleTokenRE = regexp.MustCompile(`confirm token (is not one this server's preview gave|does not match)`)

// staleToken says whether err is that refusal.
func staleToken(err error) bool {
	return err != nil && fault.KindOf(err) == fault.Precondition && staleTokenRE.MatchString(err.Error())
}

// deleteWithRetry confirms a delete with the token of the preview shown. When
// the server says the token is stale, because something changed between the
// preview and the confirmation, it previews again and shows the new preview
// instead of stopping with the bare refusal. It never repeats the delete on
// its own, with --yes or not: the token digests more than a client sees (the
// catalog's rows, the manifests), so a preview that looks the same is a weaker
// promise than the server's. A person at a terminal is asked again about the
// new preview; with no terminal, or with --yes, nothing is deleted and the
// refusal says to run it again.
func (a *app) deleteWithRetry(ctx context.Context, cmd *cobra.Command, c *client.Client, tenantName string, target *v1.CorrectionTarget,
	reason, typed string, shown *v1.DeletePreview, yes, override bool, overrideReason string) error {
	err := a.deleteConfirmed(ctx, cmd, c, tenantName, target, reason, shown.GetConfirm(), override, overrideReason)
	if !staleToken(err) {
		return err
	}
	again, perr := call(ctx, c, cmd, func(ctx context.Context) (*v1.DeleteResponse, error) {
		return c.Corrections.Delete(ctx, &v1.DeleteRequest{Tenant: tenantName, Target: target, Reason: reason, ValidateOnly: true,
			OverrideRetention: override, OverrideReason: overrideReason})
	})
	if perr != nil {
		return perr
	}
	fresh := again.GetPreview()
	if !a.opts.json {
		if werr := a.write(func(w io.Writer) error {
			return output.Details(w, a.style(), a.previewDetails(target, fresh))
		}); werr != nil {
			return werr
		}
	}
	if herr := heldRefusal(tenantName, fresh); herr != nil {
		return herr
	}
	if yes || a.env.Stdin == nil || !a.terminal() {
		return fault.New(fault.Precondition, "nothing was deleted: the target changed since the preview; run it again")
	}
	if cerr := a.confirmTyped(false, typed, "deleted", "delete what the new preview above shows"); cerr != nil {
		return cerr
	}
	return a.deleteConfirmed(ctx, cmd, c, tenantName, target, reason, fresh.GetConfirm(), override, overrideReason)
}
