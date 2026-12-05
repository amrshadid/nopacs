// SPDX-License-Identifier: Apache-2.0

package mcpgate

import (
	"crypto/sha256"
	"encoding/base64"
	"html/template"
	"net/http"
	"net/url"
)

// pageStyle is the approval page's only style. It is allowed by its hash
// in the Content Security Policy, so the page runs no script and loads
// nothing, and an injected style or script would not apply.
const pageStyle = `body{font-family:system-ui,sans-serif;max-width:36rem;margin:3rem auto;padding:0 1rem;line-height:1.5;color:#1b1b1b}` +
	`h1{font-size:1.4rem}.box{border:1px solid #ccc;border-radius:6px;padding:.75rem 1rem;margin:1rem 0}` +
	`.host{font-weight:bold;font-size:1.1rem}.err{border-color:#b00020;color:#b00020}code{word-break:break-all}` +
	`input[type=password]{width:100%;padding:.5rem;font-family:monospace;box-sizing:border-box}` +
	`button{padding:.5rem 1rem;margin:.5rem .5rem 0 0}`

// styleHash is pageStyle's CSP hash source (CSP Level 3, "hash-source").
var styleHash = func() string {
	sum := sha256.Sum256([]byte(pageStyle))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}()

// pageTemplate is the approval page. html/template escapes every value it
// is given by where it stands.
var pageTemplate = template.Must(template.New("approve").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex"><title>Connect an assistant to the archive</title><style>{{.Style}}</style></head>
<body>
<h1>Connect an assistant to the archive</h1>
<p>A client named <strong>{{.Client}}</strong> asks to use the archive {{if .Archive}}at <code>{{.Archive}}</code> {{end}}through this gateway.
The name is the client's own and proves nothing; where it sends you does:</p>
<div class="box">After you approve, your browser goes to<br><span class="host">{{.Host}}</span><br><code>{{.Redirect}}</code></div>
<p>If you did not start connecting an assistant just now, or that is not your assistant's address, deny.</p>
<p>Paste a key of the archive. The assistant then works with that key's grants and no more, and every call it makes is in the archive's audit log under the key.
Use a <strong>masked</strong> key (nopacs key create --masked): the assistant's provider is an outside service, and a masked key is never answered an original value.
Revoking the key cuts the assistant off.</p>
{{if .Error}}<div class="box err" role="alert">{{.Error}}</div>{{end}}
<form method="post" action="/oauth/authorize">
{{range .Fields}}<input type="hidden" name="{{.Name}}" value="{{.Value}}">
{{end}}<input type="hidden" name="csrf" value="{{.CSRF}}">
<label for="key">Key</label>
<input id="key" type="password" name="key" autocomplete="off" spellcheck="false" autofocus>
<button type="submit" name="action" value="approve">Approve</button>
<button type="submit" name="action" value="deny">Deny</button>
</form>
</body></html>
`))

// errorTemplate is the page of a request that cannot be sent back.
var errorTemplate = template.Must(template.New("refused").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="robots" content="noindex"><title>Connection refused</title><style>{{.Style}}</style></head>
<body><h1>This connection cannot go on</h1><div class="box err" role="alert">{{.Error}}</div></body></html>
`))

// field is one hidden field of the form: a parameter of the request, sent
// again with the approval.
type field struct{ Name, Value string }

// page shows the approval page for a request.
func (g *Gateway) page(w http.ResponseWriter, status int, a authRequest, cookie, msg string) {
	host := a.redirect
	origin := ""
	if u, err := url.Parse(a.redirect); err == nil {
		host, origin = u.Host, u.Scheme+"://"+u.Host
	}
	fields := []field{
		{"response_type", "code"}, {"client_id", a.clientID}, {"redirect_uri", a.redirect}, {"state", a.state},
		{"code_challenge", a.challenge}, {"code_challenge_method", "S256"},
	}
	if a.resource != "" {
		fields = append(fields, field{"resource", a.resource})
	}
	// The form posts here and then redirects to the client: browsers apply
	// form-action to that redirect too, so the client's origin is allowed.
	securePage(w, "form-action 'self' "+origin)
	w.WriteHeader(status)
	_ = pageTemplate.Execute(w, map[string]any{
		"Style": template.CSS(pageStyle), "Client": a.reg.Name, "Archive": g.cfg.Archive, // #nosec G203 -- a constant of this file
		"Host": host, "Redirect": a.redirect, "Error": msg, "Fields": fields, "CSRF": g.csrfToken(cookie, a),
	})
}

// errorPage shows a refusal that is not sent back to the client.
func (g *Gateway) errorPage(w http.ResponseWriter, status int, msg string) {
	securePage(w, "form-action 'none'")
	w.WriteHeader(status)
	_ = errorTemplate.Execute(w, map[string]any{"Style": template.CSS(pageStyle), "Error": msg}) // #nosec G203 -- a constant of this file
}

// securePage sets the headers of a page: no script, no frame, nothing
// loaded but its own style, not cached.
func securePage(w http.ResponseWriter, formAction string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src "+styleHash+"; "+formAction+"; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	noStore(w)
}
