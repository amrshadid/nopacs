// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/mcp"
)

// rejectionTools are the read tools of rejection notes. The server answers
// a masked key that no rejection exists, so through such a key both tools
// answer not found: which instances a sender rejected is a trail of the
// original data, never a masked key's.
func (t *mcpTools) rejectionTools() []mcp.Tool {
	return []mcp.Tool{
		{
			Name: "list_rejections", Title: "List rejection notes",
			Description: "List the rejection notes (IHE IOCM Key Object Selection documents) a tenant's receivers took, the newest first: the title, the state and the targets by outcome. A masked key is answered not found.",
			InputSchema: schema([]string{"tenant"}, schemaTenant, schemaLimit, schemaPage),
			Call:        t.listRejections,
		},
		{
			Name: "get_rejection", Title: "A rejection note",
			Description: "Read one rejection note and, page by page, each instance it names with its outcome and the correction that hid it. A masked key is answered not found.",
			InputSchema: schema([]string{"tenant", "id"}, schemaTenant,
				`"id": {"type": "string", "description": "The rejection's id, as list_rejections answers it."}`,
				schemaLimit, schemaPage),
			Call: t.getRejection,
		},
	}
}

// listRejections answers list_rejections.
func (t *mcpTools) listRejections(ctx context.Context, args mcp.Args) (string, error) {
	tenant, _, err := tenantAnd(args, "tenant")
	if err != nil {
		return "", err
	}
	size, token, err := mcpPage(args, mcpDefaultRows, mcpMaxRows)
	if err != nil {
		return "", err
	}
	res, err := mcpCall(ctx, t, "list rejections", func(ctx context.Context) (*v1.ListRejectionsResponse, error) {
		return t.c.Rejections.ListRejections(ctx, &v1.ListRejectionsRequest{Tenant: tenant, PageSize: size, PageToken: token})
	})
	if err != nil {
		return "", err
	}
	rows, err := rowsOf(res.GetRejections())
	if err != nil {
		return "", err
	}
	return rowsAnswer("rejections", rows, res.GetNextPageToken(), nil)
}

// getRejection answers get_rejection.
func (t *mcpTools) getRejection(ctx context.Context, args mcp.Args) (string, error) {
	tenant, id, err := tenantAnd(args, "id")
	if err != nil {
		return "", err
	}
	size, token, err := mcpPage(args, mcpDefaultRows, mcpMaxRows)
	if err != nil {
		return "", err
	}
	res, err := mcpCall(ctx, t, "get rejection", func(ctx context.Context) (*v1.GetRejectionResponse, error) {
		return t.c.Rejections.GetRejection(ctx, &v1.GetRejectionRequest{Tenant: tenant, Id: id, PageSize: size, PageToken: token})
	})
	if err != nil {
		return "", err
	}
	return messageAnswer(res)
}
