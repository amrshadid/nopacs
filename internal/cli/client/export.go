package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"

	connect "connectrpc.com/connect/v2"

	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/fault"
)

// OpenExport sends the plain HTTP GET of a tenant's bulk export with the
// query parameters given (q, level, format, fields, spreadsheet_safe) and
// returns the open response, which the caller closes. The response is
// returned whatever its status; ExportFailure reads a refusal. The stream has
// no deadline of its own: it lasts as long as ctx. A failure to reach the
// server is a fault error that says where.
func (c *Client) OpenExport(ctx context.Context, tenant string, params url.Values) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/tenants/"+url.PathEscape(tenant)+"/export?"+params.Encode(), nil)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "cannot make the export request")
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, c.classify(ctx, err)
	}
	return res, nil
}

// ExportFailure turns the refusal a plain route answers (a JSON body with
// the API's code and message) into a *CallError, with the kind the code
// maps to and the request id from the response.
func ExportFailure(res *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	var doc struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	kind, msg := fault.Unavailable, "the server answered "+res.Status
	if json.Unmarshal(body, &doc) == nil && doc.Code != "" {
		var code connect.Code
		if code.UnmarshalText([]byte(doc.Code)) == nil {
			kind = codes.Kind(code)
		}
		if doc.Message != "" {
			msg = doc.Message
		}
	}
	return &CallError{What: "export", RequestID: res.Header.Get(RequestIDHeader), err: fault.New(kind, msg)}
}
