package tui

import (
	"context"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	private "github.com/amrshadid/nopacs/internal/secret"
)

// This file holds the forms that add a DICOMweb (STOW-RS) sender and that
// change a sender of either type. A sender's credential comes in from a file
// only its owner can read, or from a field drawn as stars; it is sent once and
// never read back, since the server answers only whether one is held.

// The labels of the sender forms' fields, read back by label because a form's
// fields depend on the sender's type.
const (
	lblSURL     = "URL"
	lblSAuth    = "Sign-in"
	lblSUser    = "User name"
	lblSHeader  = "Header name"
	lblSFile    = "Credential file"
	lblSCred    = "Credential"
	lblSPerReq  = "Instances per request"
	lblSMaxReq  = "Max request size"
	lblSHost    = "Host"
	lblSCalled  = "Its AE title"
	lblSCalling = "Our AE title"
	lblSAssoc   = "Associations"
	lblSRate    = "Bytes per second"
	lblSConnect = "Connect wait"
	lblSAnswer  = "Answer wait"
	lblSTLS     = "TLS"
	lblSTLSCA   = "TLS CA file"
	lblSTLSCert = "TLS certificate file"
	lblSTLSKey  = "TLS private key file"
	lblSTLSName = "TLS server name"
)

// maxStowCredential is the contract's limit on a credential, 4096 bytes; a file
// is read one byte past it so a longer one is refused, not cut.
const maxStowCredential = 4096

// stowAuthWords are the sign-in kinds of a DICOMweb sender, by the contract's
// own names, and stowAuths their enum values in the same order.
var (
	stowAuthWords = []string{"none", "basic", "bearer", "header"}
	stowAuths     = []v1.StowAuthentication{v1.StowAuthentication_STOW_AUTHENTICATION_NONE, v1.StowAuthentication_STOW_AUTHENTICATION_BASIC,
		v1.StowAuthentication_STOW_AUTHENTICATION_BEARER, v1.StowAuthentication_STOW_AUTHENTICATION_HEADER}
)

// stowAuthIndex is the position of an authentication among the choices.
func stowAuthIndex(a v1.StowAuthentication) int {
	for i, v := range stowAuths {
		if v == a {
			return i
		}
	}
	return 0
}

// readStowCredential reads a credential from the file a person names, which
// must be readable only by its owner (a secret others can read is a secret
// others can use), or takes the one typed; never both. The messages name the
// source and never show any of the credential.
func readStowCredential(file, typed string) (string, error) {
	if file != "" && typed != "" {
		return "", fault.New(fault.Invalid, "give the credential in one place: a file or the field, not both")
	}
	v := typed
	if file != "" {
		f, err := private.OpenPrivate(file)
		if err != nil {
			msg := strings.ReplaceAll(strings.TrimPrefix(fault.Message(err), "secret: "), "the key file ", "the credential file ")
			if fault.KindOf(err) == fault.NotFound {
				msg = "cannot read " + clean(file) + ": it does not exist"
			}
			return "", fault.Wrap(fault.Invalid, err, msg)
		}
		defer func() { _ = f.Close() }()
		b, err := io.ReadAll(io.LimitReader(f, maxStowCredential+3))
		if err != nil {
			return "", fault.Wrap(fault.Invalid, err, "cannot read "+clean(file))
		}
		v = strings.TrimRight(string(b), "\r\n")
		if strings.TrimSpace(v) == "" {
			return "", fault.New(fault.Invalid, clean(file)+" is empty")
		}
	}
	if len(v) > maxStowCredential {
		return "", fault.New(fault.Invalid, "the credential is longer than 4096 bytes")
	}
	return v, nil
}

// spanText writes a length of time as the form takes it back: whole hours,
// minutes or seconds.
func spanText(d *durationpb.Duration) string {
	if d == nil {
		return ""
	}
	v := d.AsDuration()
	switch {
	case v <= 0:
		return ""
	case v%time.Hour == 0:
		return strconv.Itoa(int(v/time.Hour)) + "h"
	case v%time.Minute == 0:
		return strconv.Itoa(int(v/time.Minute)) + "m"
	}
	return strconv.Itoa(int(v/time.Second)) + "s"
}

// parseSpanField reads a length of time typed in a form, for the field named.
func parseSpanField(label, text string) (*durationpb.Duration, error) {
	d, err := output.ParseSpan(text)
	if err != nil {
		return nil, fault.New(fault.Invalid, label+" is a length of time: a number and s, m or h, such as 30s")
	}
	return durationpb.New(d), nil
}

// sizeField reads a size typed in a form, such as 256MiB.
func sizeField(label, text string) (int64, error) {
	n, err := settings.ParseSize(text)
	if err != nil {
		return 0, fault.New(fault.Invalid, label+" is a size such as 256MiB: "+err.Error())
	}
	return n, nil
}

// stowFields are the fields that describe a DICOMweb sender's destination.
func stowFields(auth int, url, user, header, perReq, maxReq string) []formField {
	return []formField{
		filled(lblSURL, "the peer's base URL, such as https://pacs2.lab.example/dicom-web; requests go to its /studies", url),
		{label: lblSAuth, choices: stowAuthWords, sel: auth, hint: "how each request proves who sends it: none, basic (user and password), bearer (a token) or header (a value in a named header)"},
		filled(lblSUser, "basic only: the user name; it is not a secret", user),
		filled(lblSHeader, "header only: the header's name, such as X-Api-Key", header),
		{label: lblSFile, hint: "the path of a file only you can read, holding the password, token or value"},
		{label: lblSCred, hint: "or type it here: drawn as stars, sent once, kept sealed on the server and never shown", hidden: true},
		filled(lblSPerReq, "optional: the most instances in one request, 1 to 1000 (default 64)", perReq),
		filled(lblSMaxReq, "optional: the most bytes in one request, such as 256MiB (default 256MiB)", maxReq),
	}
}

// newAddStowSender asks for what a DICOMweb sender needs: the peer's URL, how
// requests sign in and the credential.
func newAddStowSender(c *ctx, tenant, name string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Add DICOMweb sender " + clean(name),
		intro: []string{
			"Instances are sent to the peer's DICOMweb service by STOW-RS. The peer must be reachable from the server and allowed by the installation's list of destinations. The sender starts switched off.",
			"Give the credential as a file only you can read, or type it in its field; it is never shown again.",
		},
		fields:  stowFields(0, "", "", "", "", ""),
		verb:    "add",
		refusal: true,
		cmd:     "nopacs sender create " + clean(tenant) + " " + clean(name) + " --type stow --url U --authentication KIND --credential-file PATH",
		topic:   topicSenders,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		st, err := stowFromForm(f)
		if err != nil {
			return nil, err
		}
		credFile, typed := f.valueOf(lblSFile), f.valueOf(lblSCred)
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			cred, err := readStowCredential(credFile, typed)
			if err != nil {
				return failMsg{err}
			}
			st.Credential = cred
			_, err = client.Call(ctx, cl, "sender create", func(ctx context.Context) (*v1.CreateSenderResponse, error) {
				return cl.Senders.CreateSender(ctx, &v1.CreateSenderRequest{Tenant: tenant, Sender: &v1.Sender{Name: name, Type: &v1.Sender_Stow{Stow: st}}})
			})
			if err != nil {
				return failMsg{err}
			}
			return actionDoneMsg{note: "sender " + clean(name) + " added, switched off; press e on it to switch it on", seek: name}
		}), nil
	}
	return f
}

// stowFromForm builds the destination a form describes, the credential apart,
// and checks what the contract asks before anything is sent: the user name only
// with basic, the header only with header, a credential with every sign-in but
// none.
func stowFromForm(f formScreen) (*v1.StowSender, error) {
	auth := stowAuths[f.fields[f.index(lblSAuth)].sel]
	st := &v1.StowSender{Url: f.valueOf(lblSURL), Authentication: auth, Username: f.valueOf(lblSUser), HeaderName: f.valueOf(lblSHeader)}
	if st.Url == "" {
		return nil, fault.New(fault.Invalid, "give the peer's URL")
	}
	hasCred := f.valueOf(lblSFile) != "" || f.valueOf(lblSCred) != ""
	switch auth {
	case v1.StowAuthentication_STOW_AUTHENTICATION_NONE:
		if st.Username != "" || st.HeaderName != "" || hasCred {
			return nil, fault.New(fault.Invalid, "sign-in none takes no user name, header or credential: clear them or choose another sign-in")
		}
	case v1.StowAuthentication_STOW_AUTHENTICATION_BASIC:
		if st.Username == "" {
			return nil, fault.New(fault.Invalid, "basic sign-in needs the user name")
		}
		st.HeaderName = ""
	case v1.StowAuthentication_STOW_AUTHENTICATION_HEADER:
		if st.HeaderName == "" {
			return nil, fault.New(fault.Invalid, "header sign-in needs the header's name")
		}
		st.Username = ""
	default:
		st.Username, st.HeaderName = "", ""
	}
	if auth != v1.StowAuthentication_STOW_AUTHENTICATION_NONE && !hasCred {
		return nil, fault.New(fault.Invalid, "this sign-in needs a credential: name a file that holds it, or type it in its field")
	}
	if v := f.valueOf(lblSPerReq); v != "" {
		n, err := wholeIn(v, "the instances per request", 1, 1000)
		if err != nil {
			return nil, err
		}
		st.MaxInstancesPerRequest = n
	}
	if v := f.valueOf(lblSMaxReq); v != "" {
		n, err := sizeField("the largest request", v)
		if err != nil {
			return nil, err
		}
		st.MaxRequestBytes = n
	}
	return st, nil
}

// newEditSenderForm is the form that changes a sender: each field starts at
// what the sender holds and only the fields changed are sent, named in the
// update mask. A DICOMweb sender's credential is never shown; a new one is
// given again when the URL or the sign-in changes, as the server asks.
func newEditSenderForm(c *ctx, tenant string, s *v1.Sender) screen {
	enabled := 0
	if s.GetEnabled() {
		enabled = 1
	}
	assoc := ""
	if n := s.GetMaxAssociations(); n > 0 {
		assoc = strconv.Itoa(int(n))
	}
	rate := ""
	if n := s.GetMaxBytesPerSecond(); n > 0 {
		rate = settings.FormatSize(n)
	}
	fields := []formField{{label: lblEnabled, choices: []string{"no", "yes"}, sel: enabled}}
	var tls *v1.SenderTls
	switch {
	case s.GetStow() != nil:
		st := s.GetStow()
		perReq, maxReq := "", ""
		if n := st.GetMaxInstancesPerRequest(); n > 0 {
			perReq = strconv.Itoa(int(n))
		}
		if n := st.GetMaxRequestBytes(); n > 0 {
			maxReq = settings.FormatSize(n)
		}
		fields = append(fields, stowFields(stowAuthIndex(st.GetAuthentication()), st.GetUrl(), st.GetUsername(), st.GetHeaderName(), perReq, maxReq)...)
		tls = st.GetTls()
	default:
		d := s.GetDimse()
		fields = append(fields,
			filled(lblSHost, "the peer's name or address", d.GetHost()),
			filled(lblPort, "the peer's port", strconv.Itoa(int(d.GetPort()))),
			filled(lblSCalled, "the peer's AE title", d.GetCalledAeTitle()),
			filled(lblSCalling, "the title this server calls with", d.GetCallingAeTitle()))
		tls = d.GetTls()
	}
	tlsOn := 0
	if tls != nil {
		tlsOn = 1
	}
	fields = append(fields,
		filled(lblSAssoc, "the most associations (requests, for DICOMweb) at once, 1 to 16", assoc),
		filled(lblSRate, "the most bytes a second, such as 10MiB; 0 for no bound of its own", rate),
		filled(lblSConnect, "how long to wait for a connection, such as 30s", spanText(s.GetConnectTimeout())),
		filled(lblSAnswer, "how long to wait for the peer's answer, such as 5m", spanText(s.GetResponseTimeout())),
		formField{label: lblSTLS, choices: []string{"off", "on"}, sel: tlsOn, hint: "the files below are names in the tenant's TLS directory on the server"},
		filled(lblSTLSCA, "the PEM file of authorities the peer's certificate must chain to", tls.GetCaFile()),
		filled(lblSTLSCert, "the PEM certificate chain this server shows; goes with the private key file", tls.GetCertificateFile()),
		filled(lblSTLSKey, "the PEM private key file of that certificate: a file name, not the key", tls.GetPrivateKeyFile()),
		filled(lblSTLSName, "the name the peer's certificate must be issued for, when it is not the host", tls.GetServerName()))
	f := formScreen{
		base:    base{c.newID()},
		heading: "Change sender " + clean(s.GetName()),
		intro: []string{
			"Change what you need; only the fields you change are sent. A sender's type does not change. The credential of a DICOMweb sender is never shown: give it again, as a file or in its field, when you change the URL or the sign-in.",
		},
		fields:  fields,
		verb:    "save",
		refusal: true,
		cmd:     "nopacs sender update " + clean(tenant) + " " + clean(s.GetName()) + " --FIELD VALUE",
		topic:   topicSenders,
	}
	start := f
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		next, paths, credFile, typed, err := senderChanges(f, start, s)
		if err != nil {
			return nil, err
		}
		if len(paths) == 0 {
			return nil, fault.New(fault.Invalid, "nothing changed: change a field, or esc to leave it as it is")
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			if next.GetStow() != nil && slices.Contains(paths, "stow.credential") {
				cred, err := readStowCredential(credFile, typed)
				if err != nil {
					return failMsg{err}
				}
				next.GetStow().Credential = cred
			}
			res, err := client.Call(ctx, cl, "sender update", func(ctx context.Context) (*v1.UpdateSenderResponse, error) {
				return cl.Senders.UpdateSender(ctx, &v1.UpdateSenderRequest{Tenant: tenant, Sender: next, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}})
			})
			return answer(res, err, func(*v1.UpdateSenderResponse) tea.Msg {
				return actionDoneMsg{note: "sender " + clean(next.GetName()) + " changed: " + strings.Join(paths, ", ")}
			})
		}), nil
	}
	return f
}

// senderChanges compares an edit form with the form as it was filled from the
// sender, and returns the sender to send, the mask paths of what the person
// changed, and where the credential comes from. A field left as it was is never
// sent.
func senderChanges(f, start formScreen, s *v1.Sender) (next *v1.Sender, paths []string, credFile, typed string, err error) {
	next = &v1.Sender{Name: s.GetName()}
	changed := func(label string) bool { return f.index(label) >= 0 && f.valueOf(label) != start.valueOf(label) }
	add := func(p string) { paths = append(paths, p) }
	if changed(lblEnabled) {
		next.Enabled = f.valueOf(lblEnabled) == "yes"
		add("enabled")
	}
	if changed(lblSAssoc) {
		if next.MaxAssociations, err = wholeIn(f.valueOf(lblSAssoc), "the associations", 1, 16); err != nil {
			return nil, nil, "", "", err
		}
		add("max_associations")
	}
	if changed(lblSRate) {
		if next.MaxBytesPerSecond, err = sizeField("the bytes per second", orWords(f.valueOf(lblSRate), "0")); err != nil {
			return nil, nil, "", "", err
		}
		add("max_bytes_per_second")
	}
	if changed(lblSConnect) {
		if next.ConnectTimeout, err = parseSpanField("the connect wait", f.valueOf(lblSConnect)); err != nil {
			return nil, nil, "", "", err
		}
		add("connect_timeout")
	}
	if changed(lblSAnswer) {
		if next.ResponseTimeout, err = parseSpanField("the answer wait", f.valueOf(lblSAnswer)); err != nil {
			return nil, nil, "", "", err
		}
		add("response_timeout")
	}
	prefix := "dimse"
	var setTLS func(*v1.SenderTls)
	if st := s.GetStow(); st != nil {
		prefix = "stow"
		ch, p, file, tp, err := stowChanges(f, changed)
		if err != nil {
			return nil, nil, "", "", err
		}
		next.Type, credFile, typed = &v1.Sender_Stow{Stow: ch}, file, tp
		paths = append(paths, p...)
		setTLS = func(t *v1.SenderTls) { ch.Tls = t }
	} else {
		d := &v1.DimseSender{}
		next.Type = &v1.Sender_Dimse{Dimse: d}
		if changed(lblSHost) {
			if f.valueOf(lblSHost) == "" {
				return nil, nil, "", "", fault.New(fault.Invalid, "the host is required")
			}
			d.Host = f.valueOf(lblSHost)
			add("dimse.host")
		}
		if changed(lblPort) {
			if d.Port, err = parsePort(f.valueOf(lblPort)); err != nil {
				return nil, nil, "", "", err
			}
			add("dimse.port")
		}
		if changed(lblSCalled) {
			if f.valueOf(lblSCalled) == "" {
				return nil, nil, "", "", fault.New(fault.Invalid, "the peer's AE title is required")
			}
			d.CalledAeTitle = f.valueOf(lblSCalled)
			add("dimse.called_ae_title")
		}
		if changed(lblSCalling) {
			if f.valueOf(lblSCalling) == "" {
				return nil, nil, "", "", fault.New(fault.Invalid, "our AE title is required")
			}
			d.CallingAeTitle = f.valueOf(lblSCalling)
			add("dimse.calling_ae_title")
		}
		setTLS = func(t *v1.SenderTls) { d.Tls = t }
	}
	tp, err := tlsEdit(f, changed, prefix, setTLS)
	if err != nil {
		return nil, nil, "", "", err
	}
	paths = append(paths, tp...)
	return next, paths, credFile, typed, nil
}

// tlsEdit reads the TLS fields of an edit form of a sender or a node: the mask
// paths of what changed, and the settings to send set through setTLS. Turning
// TLS on names a file; turning it off names the whole settings, sent absent.
func tlsEdit(f formScreen, changed func(string) bool, prefix string, setTLS func(*v1.SenderTls)) ([]string, error) {
	var paths []string
	switch tp := tlsPaths(f, changed, prefix); {
	case f.valueOf(lblSTLS) == "on" && changed(lblSTLS) && len(tp) == 0:
		// Said here: with no file named the change would send nothing and
		// be answered "nothing changed", which hides what is missing.
		if prefix == "dimse" {
			return nil, fault.New(fault.Invalid, "TLS on needs the CA file the peer's certificate must chain to: name it in "+lblSTLSCA+" (a file in the tenant's TLS directory on the server)")
		}
		return nil, fault.New(fault.Invalid, "TLS on names at least one file below (the CA file, or a client certificate and its key); an https URL alone already uses the system's authorities")
	case f.valueOf(lblSTLS) == "off":
		if changed(lblSTLS) {
			paths = append(paths, prefix+".tls")
		}
	case len(tp) > 0:
		setTLS(&v1.SenderTls{CaFile: f.valueOf(lblSTLSCA), CertificateFile: f.valueOf(lblSTLSCert),
			PrivateKeyFile: f.valueOf(lblSTLSKey), ServerName: f.valueOf(lblSTLSName)})
		paths = append(paths, tp...)
	}
	return paths, nil
}

// tlsPaths are the mask paths of the TLS fields a person changed. Turning TLS
// on names every field that holds a value, since the peer then needs them
// together; changing a field of TLS already on names that field alone.
func tlsPaths(f formScreen, changed func(string) bool, prefix string) []string {
	if f.valueOf(lblSTLS) == "off" {
		return nil
	}
	turnedOn := changed(lblSTLS)
	var out []string
	for _, p := range []struct{ label, path string }{{lblSTLSCA, "ca_file"}, {lblSTLSCert, "certificate_file"}, {lblSTLSKey, "private_key_file"}, {lblSTLSName, "server_name"}} {
		if changed(p.label) || (turnedOn && f.valueOf(p.label) != "") {
			out = append(out, prefix+".tls."+p.path)
		}
	}
	return out
}

// stowChanges reads the destination fields of a DICOMweb sender's edit form: the
// changed ones, the credential's source, and the pairing the server asks for
// (a changed URL or sign-in comes with the credential, a sign-in of none clears
// the user name, header and credential).
func stowChanges(f formScreen, changed func(string) bool) (st *v1.StowSender, paths []string, credFile, typed string, err error) {
	st = &v1.StowSender{}
	auth := stowAuths[f.fields[f.index(lblSAuth)].sel]
	credFile, typed = f.valueOf(lblSFile), f.valueOf(lblSCred)
	given := credFile != "" || typed != ""
	authChanged, urlChanged := changed(lblSAuth), changed(lblSURL)
	if urlChanged {
		if f.valueOf(lblSURL) == "" {
			return nil, nil, "", "", fault.New(fault.Invalid, "the peer's URL is required")
		}
		st.Url = f.valueOf(lblSURL)
		paths = append(paths, "stow.url")
	}
	if authChanged {
		st.Authentication = auth
		paths = append(paths, "stow.authentication")
	}
	userWanted, headerWanted := auth == v1.StowAuthentication_STOW_AUTHENTICATION_BASIC, auth == v1.StowAuthentication_STOW_AUTHENTICATION_HEADER
	// A name typed for a sign-in that takes none would be cleared, not kept:
	// it is refused so the person knows it was not used.
	if changed(lblSUser) && !userWanted && f.valueOf(lblSUser) != "" {
		return nil, nil, "", "", fault.New(fault.Invalid, "a user name goes with basic sign-in only; "+stowAuthWords[f.fields[f.index(lblSAuth)].sel]+" sign-in takes none: clear the user name")
	}
	if changed(lblSHeader) && !headerWanted && f.valueOf(lblSHeader) != "" {
		return nil, nil, "", "", fault.New(fault.Invalid, "a header name goes with header sign-in only; "+stowAuthWords[f.fields[f.index(lblSAuth)].sel]+" sign-in takes none: clear the header name")
	}
	if authChanged || changed(lblSUser) {
		if userWanted {
			if f.valueOf(lblSUser) == "" {
				return nil, nil, "", "", fault.New(fault.Invalid, "basic sign-in needs the user name")
			}
			st.Username = f.valueOf(lblSUser)
		}
		paths = append(paths, "stow.username")
	}
	if authChanged || changed(lblSHeader) {
		if headerWanted {
			if f.valueOf(lblSHeader) == "" {
				return nil, nil, "", "", fault.New(fault.Invalid, "header sign-in needs the header's name")
			}
			st.HeaderName = f.valueOf(lblSHeader)
		}
		paths = append(paths, "stow.header_name")
	}
	none := auth == v1.StowAuthentication_STOW_AUTHENTICATION_NONE
	switch {
	case none && given:
		return nil, nil, "", "", fault.New(fault.Invalid, "sign-in none takes no credential: clear the credential fields")
	case none && authChanged:
		paths = append(paths, "stow.credential")
	case !none && (urlChanged || authChanged) && !given:
		return nil, nil, "", "", fault.New(fault.Invalid, "a changed URL or sign-in needs the credential given again: name a file that holds it, or type it in its field")
	case !none && given:
		paths = append(paths, "stow.credential")
	}
	if changed(lblSPerReq) {
		if st.MaxInstancesPerRequest, err = wholeIn(f.valueOf(lblSPerReq), "the instances per request", 1, 1000); err != nil {
			return nil, nil, "", "", err
		}
		paths = append(paths, "stow.max_instances_per_request")
	}
	if changed(lblSMaxReq) {
		if st.MaxRequestBytes, err = sizeField("the largest request", f.valueOf(lblSMaxReq)); err != nil {
			return nil, nil, "", "", err
		}
		paths = append(paths, "stow.max_request_bytes")
	}
	return st, paths, credFile, typed, nil
}
