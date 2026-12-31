// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	connect "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/grpchealth/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/localsock"
)

// RequestIDHeader is the response header in which the server returns the id
// it made for the request, on success and on error alike; the contract says a
// client cannot set it.
const RequestIDHeader = "Nopacs-Request-Id"

// maxMessage is the contract's limit on a message, 4 MB. Setting it here too
// means an answer larger than the server may send is refused rather than read
// into memory.
const maxMessage = 4 << 20

// Client holds the service clients of the API over one transport.
type Client struct {
	// Tenants is the TenantService.
	Tenants nopacsv1connect.TenantServiceClient
	// Access is the AccessService: keys, grants and WhoAmI.
	Access nopacsv1connect.AccessServiceClient
	// Settings is the SettingsService.
	Settings nopacsv1connect.SettingsServiceClient
	// Audit is the AuditService.
	Audit nopacsv1connect.AuditServiceClient
	// Storages is the StorageService.
	Storages nopacsv1connect.StorageServiceClient
	// Receivers is the ReceiverService.
	Receivers nopacsv1connect.ReceiverServiceClient
	// Receptions is the ReceptionService.
	Receptions nopacsv1connect.ReceptionServiceClient
	// Quarantine is the QuarantineService.
	Quarantine nopacsv1connect.QuarantineServiceClient
	// Monitor is the MonitorService.
	Monitor nopacsv1connect.MonitorServiceClient
	// Catalog is the CatalogService.
	Catalog nopacsv1connect.CatalogServiceClient
	// Metadata is the MetadataService.
	Metadata nopacsv1connect.MetadataServiceClient
	// Data is the DataService.
	Data nopacsv1connect.DataServiceClient
	// Senders is the SenderService.
	Senders nopacsv1connect.SenderServiceClient
	// Jobs is the JobService.
	Jobs nopacsv1connect.JobServiceClient
	// Profiles is the ProfileService.
	Profiles nopacsv1connect.ProfileServiceClient
	// Deid is the DeidService.
	Deid nopacsv1connect.DeidServiceClient
	// AuditSeal is the AuditSealService.
	AuditSeal nopacsv1connect.AuditSealServiceClient
	// Corrections is the CorrectionService.
	Corrections nopacsv1connect.CorrectionServiceClient
	// Rejections is the RejectionService.
	Rejections nopacsv1connect.RejectionServiceClient
	// Replicas is the ReplicaService.
	Replicas nopacsv1connect.ReplicaServiceClient
	// Retention is the RetentionService.
	Retention nopacsv1connect.RetentionServiceClient
	// Routes is the RouteService.
	Routes nopacsv1connect.RouteServiceClient
	// Transfers is the TransferService.
	Transfers nopacsv1connect.TransferServiceClient
	// Search is the SearchService.
	Search nopacsv1connect.SearchServiceClient
	// Topics is the TopicService.
	Topics nopacsv1connect.TopicServiceClient
	// Webhooks is the WebhookService.
	Webhooks nopacsv1connect.WebhookServiceClient
	// Nodes is the NodeService.
	Nodes nopacsv1connect.NodeServiceClient
	// Worklist is the WorklistService.
	Worklist nopacsv1connect.WorklistServiceClient
	// Prepared is the PreparedService.
	Prepared nopacsv1connect.PreparedServiceClient
	// Backups is the BackupService.
	Backups nopacsv1connect.BackupServiceClient
	// Downloads is the DownloadService.
	Downloads nopacsv1connect.DownloadServiceClient
	// StudyLinks is the StudyLinkService.
	StudyLinks nopacsv1connect.StudyLinkServiceClient
	// Datasets is the DatasetService.
	Datasets nopacsv1connect.DatasetServiceClient

	// health asks the standard health service. Its connect client has no
	// interceptor, so a call through it never carries the key: the service is
	// public, and a key sent to it would reach a server not yet known to be
	// the right one.
	health *grpchealth.Client

	timeout time.Duration
	target  string
	trust   string
	http    *http.Client
	base    string
	key     string
	// shared says http is Config.HTTP, another's, which Close leaves open.
	shared bool
}

// New makes a client for a configuration. It does not connect: the first call
// does, so a command that fails on its own arguments never touches the
// network.
func New(cfg Config) (*Client, error) {
	timeout := cfg.Timeout
	if timeout < 0 {
		return nil, fault.New(fault.Invalid, "the timeout must not be negative")
	}
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	var (
		hc       *http.Client
		base     string
		target   string
		trust    string
		interc   []connect.ClientInterceptor
		bearerK  string
		haveData = cfg.DataDir != ""
		haveSrv  = cfg.Server != ""
	)
	switch {
	case haveData == haveSrv:
		return nil, fault.New(fault.Invalid, "give either a data directory (--data-dir or "+EnvDataDir+") or a server (--server or "+EnvServer+")")
	case haveData:
		target = SocketPath(cfg.DataDir)
		if err := localsock.CheckPath(target); err != nil {
			return nil, err
		}
		hc = unixClient(target)
		// The host is a placeholder: the dialer ignores it and always opens
		// the socket. HTTP/2 without TLS is what the server speaks there.
		base = "http://nopacs.local"
	default:
		u, err := ParseServer(cfg.Server)
		if err != nil {
			return nil, err
		}
		var key string
		if !cfg.WithoutKey {
			var err error
			if key, err = ReadKey(cfg.KeyFile, cfg.getenv()); err != nil {
				return nil, err
			}
		}
		target = u.Scheme + "://" + u.Host
		trust = "this system"
		if cfg.CAFile != "" {
			trust = "the CA file " + cfg.CAFile
		}
		if cfg.HTTP != nil {
			// The shared client holds the authorities and the client
			// certificate it was made with: they were read once, when it
			// was, and are not read again for each client that shares it.
			hc = cfg.HTTP
		} else {
			var roots *x509.CertPool
			if cfg.CAFile != "" {
				if roots, err = LoadCAs(cfg.CAFile); err != nil {
					return nil, err
				}
			}
			var certs []tls.Certificate
			if cfg.ClientCert != "" || cfg.ClientKey != "" {
				if u.Scheme != "https" {
					return nil, fault.New(fault.Invalid, "a client certificate is presented only over https; the server address is "+u.Scheme+"://"+u.Host)
				}
				pair, err := LoadClientCert(cfg.ClientCert, cfg.ClientKey)
				if err != nil {
					return nil, err
				}
				certs = []tls.Certificate{pair}
			}
			hc = networkClient(u.Scheme == "https", roots, certs)
		}
		base = u.String()
		if !cfg.WithoutKey {
			bearerK = key
			interc = append(interc, bearer(key))
		}
	}
	if cfg.ClientRun != "" {
		if err := access.ValidateClientRun(cfg.ClientRun); err != nil {
			return nil, err
		}
		interc = append(interc, clientRun(cfg.ClientRun))
	}
	transport := connecthttp.NewTransport(hc, base,
		connecthttp.WithReadMaxBytes(maxMessage),
		connecthttp.WithSendMaxBytes(maxMessage))
	c := connect.NewClient(transport, append(interc, repeatedReads, downloadMark)...)
	return &Client{
		Tenants:    nopacsv1connect.NewTenantServiceClient(c),
		Access:     nopacsv1connect.NewAccessServiceClient(c),
		Settings:   nopacsv1connect.NewSettingsServiceClient(c),
		Audit:      nopacsv1connect.NewAuditServiceClient(c),
		Storages:   nopacsv1connect.NewStorageServiceClient(c),
		Receivers:  nopacsv1connect.NewReceiverServiceClient(c),
		Receptions: nopacsv1connect.NewReceptionServiceClient(c),
		Quarantine: nopacsv1connect.NewQuarantineServiceClient(c),
		Monitor:    nopacsv1connect.NewMonitorServiceClient(c),
		Catalog:    nopacsv1connect.NewCatalogServiceClient(c),
		Metadata:   nopacsv1connect.NewMetadataServiceClient(c),
		Data:       nopacsv1connect.NewDataServiceClient(c),
		Senders:    nopacsv1connect.NewSenderServiceClient(c),
		Jobs:       nopacsv1connect.NewJobServiceClient(c),
		Profiles:   nopacsv1connect.NewProfileServiceClient(c),
		Deid:       nopacsv1connect.NewDeidServiceClient(c),
		AuditSeal:  nopacsv1connect.NewAuditSealServiceClient(c),
		// The correction service's client.
		Corrections: nopacsv1connect.NewCorrectionServiceClient(c),
		Backups:     nopacsv1connect.NewBackupServiceClient(c),
		Rejections:  nopacsv1connect.NewRejectionServiceClient(c),
		Replicas:    nopacsv1connect.NewReplicaServiceClient(c),
		Retention:   nopacsv1connect.NewRetentionServiceClient(c),
		Routes:      nopacsv1connect.NewRouteServiceClient(c),
		Transfers:   nopacsv1connect.NewTransferServiceClient(c),
		Search:      nopacsv1connect.NewSearchServiceClient(c),
		Topics:      nopacsv1connect.NewTopicServiceClient(c),
		Webhooks:    nopacsv1connect.NewWebhookServiceClient(c),
		Nodes:       nopacsv1connect.NewNodeServiceClient(c),
		Worklist:    nopacsv1connect.NewWorklistServiceClient(c),
		Prepared:    nopacsv1connect.NewPreparedServiceClient(c),
		Downloads:   nopacsv1connect.NewDownloadServiceClient(c),
		StudyLinks:  nopacsv1connect.NewStudyLinkServiceClient(c),
		Datasets:    nopacsv1connect.NewDatasetServiceClient(c),
		health:      grpchealth.NewClient(connect.NewClient(transport)),
		base:        strings.TrimSuffix(base, "/"),
		key:         bearerK,
		timeout:     timeout,
		target:      target,
		trust:       trust,
		http:        hc,
		shared:      cfg.HTTP != nil && !haveData,
	}, nil
}

// Health asks the standard health service (grpc.health.v1.Health/Check)
// whether the server serves; an empty service names the whole process. The
// service needs no key and the call sends none, whatever the client holds. A
// server that is stopping answers NOT_SERVING; a server that
// cannot be reached, or that is not a nopacs server, is an error as any
// call's is.
func (c *Client) Health(ctx context.Context, service string) (grpchealth.Status, error) {
	res, err := Call(ctx, c, "health check", func(ctx context.Context) (*grpchealth.CheckResponse, error) {
		return c.health.Check(ctx, &grpchealth.CheckRequest{Service: service})
	})
	if err != nil {
		return grpchealth.StatusUnknown, err
	}
	return res.Status, nil
}

// Target says where the client's calls go: the path of the local socket, or the
// scheme and host of the server. It holds no key and no header.
func (c *Client) Target() string { return c.target }

// Base returns the address the client's calls are joined to, its path
// prefix included (a server behind a proxy under a path), with no trailing
// "/": what a path the server answers, such as a download link's, is
// joined to for a person or a program to fetch.
func (c *Client) Base() string { return c.base }

// Close releases the connections the client holds; a client made with
// Config.HTTP leaves them to that client's owner.
func (c *Client) Close() {
	if !c.shared {
		c.http.CloseIdleConnections()
	}
}

// HTTP returns the HTTP client the client's calls go through, to be given
// as Config.HTTP to other clients of the same server so they share its
// connections and its TLS settings.
func (c *Client) HTTP() *http.Client { return c.http }

// RefreshHeader is the request header, "1", by which a caller tells the
// server it repeats its reads on a timer, so the server records an
// identical read once a minute with a count instead of each time.
const RefreshHeader = "Nopacs-Refresh"

// repeatedReadsKey marks a context whose calls carry RefreshHeader.
type repeatedReadsKey struct{}

// WithRepeatedReads returns ctx whose calls tell the server they are reads
// repeated on a timer (RefreshHeader). The interactive program sets it on
// every call: its screens read again every few seconds, and each read is
// otherwise one audit entry. The server applies it to reads that succeed
// only; a change, a refusal and a failure are always recorded.
func WithRepeatedReads(ctx context.Context) context.Context {
	return context.WithValue(ctx, repeatedReadsKey{}, true)
}

// repeatedReads sends RefreshHeader on a call whose context WithRepeatedReads
// marked.
func repeatedReads(next connect.ClientFunc) connect.ClientFunc {
	return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
		if on, _ := ctx.Value(repeatedReadsKey{}).(bool); on {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				info.RequestHeader().Set(RefreshHeader, "1")
			}
		}
		return next(ctx, spec)
	}
}

// ClientRunHeader is the request header that names the run a call belongs
// to (Config.ClientRun), written into the call's audit entries.
const ClientRunHeader = "Nopacs-Client-Run"

// clientRun sends run as ClientRunHeader on every call.
func clientRun(run string) connect.ClientInterceptor {
	return func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				info.RequestHeader().Set(ClientRunHeader, run)
			}
			return next(ctx, spec)
		}
	}
}

// bearer sends the key as RFC 6750 says, in the Authorization header. It is an
// interceptor so that no call site can forget it or write it to a log.
func bearer(key string) connect.ClientInterceptor {
	return func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				info.RequestHeader().Set("Authorization", "Bearer "+key)
			}
			return next(ctx, spec)
		}
	}
}

// unixClient is an HTTP client whose every connection is the unix socket at
// path, speaking HTTP/2 without TLS (prior knowledge), as the server's local
// listener does. AF_UNIX works on Windows too, so the same code serves both.
func unixClient(path string) *http.Client {
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", path)
			},
			Protocols: protocols,
		},
		CheckRedirect: noRedirect,
	}
}

// networkClient is an HTTP client for the network: TLS 1.2 or later with the
// system's authorities, or only the authorities in roots when it is given,
// presenting certs, the client certificate, when the server asks for one,
// and HTTP/2 where the server offers it. useTLS is false only for a loopback
// http address.
//
// The floor is TLS 1.2, not 1.3, on purpose: 1.0 and 1.1 are deprecated
// (RFC 8996) and refused, but servers behind the proxies and appliances that
// institutions still run often speak 1.2 and no later, and a command line
// that cannot reach them is no safer for it. 1.2 with the AEAD suites Go
// offers is sound; the server may raise its own floor.
func networkClient(useTLS bool, roots *x509.CertPool, certs []tls.Certificate) *http.Client {
	tr := &http.Transport{
		Proxy:             http.ProxyFromEnvironment,
		ForceAttemptHTTP2: true,
	}
	if useTLS {
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, Certificates: certs}
	}
	return &http.Client{Transport: tr, CheckRedirect: noRedirect}
}

// noRedirect refuses to follow a redirect: the Authorization header would go
// with it to wherever it points, and the API does not redirect.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// CallError is the error of a failed call. It is a fault error (so
// fault.KindOf and the exit code work through it) that also knows which call
// failed and the request id the server made for it.
type CallError struct {
	// What names the call, such as "tenant create", for the message.
	What string
	// RequestID is the server's id for the request; empty when no answer came.
	RequestID string
	err       error
}

// Error returns the message and, when there is one, the request id.
func (e *CallError) Error() string {
	msg := e.What + ": " + fault.Message(e.err)
	if e.RequestID != "" {
		msg += " (request id " + e.RequestID + ")"
	}
	return msg
}

// Unwrap returns the fault error, so fault.KindOf sees its kind.
func (e *CallError) Unwrap() error { return e.err }

// Reworded returns e with message in place of the server's, its kind, its
// detail and its request id kept: for a command that names what a person wrote
// where the server names a field of the request.
func (e *CallError) Reworded(message string) *CallError {
	return &CallError{What: e.What, RequestID: e.RequestID, err: fault.Wrap(fault.KindOf(e.err), e.err, message)}
}

// Call runs one API call with the client's deadline and returns its answer. On
// failure it returns a *CallError holding the kind from the table in the
// codes package, the server's message and the request id from the response
// header. The id is read from the response whether the call succeeded or not,
// because the contract has the server send it either way.
func Call[T any](ctx context.Context, c *Client, what string, fn func(context.Context) (*T, error)) (*T, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	ctx, info := connect.NewClientContext(ctx)
	res, err := fn(ctx)
	if err == nil {
		return res, nil
	}
	return nil, &CallError{
		What:      what,
		RequestID: info.ResponseHeader().Get(RequestIDHeader),
		err:       c.classify(ctx, err),
	}
}

// Watch opens a stream of events with req and calls each with every message
// until it returns false, the stream ends or ctx does. A stream has no
// deadline of its own: it lasts as long as ctx. Its error, if it ended with
// one, is a *CallError as a call's is; a stream ended by each, or by ctx, is
// nil.
func (c *Client) Watch(ctx context.Context, req *v1.WatchRequest, each func(*v1.WatchResponse) bool) error {
	ctx, info := connect.NewClientContext(ctx)
	fail := func(err error) error {
		if ctx.Err() != nil {
			return nil
		}
		return &CallError{What: "watch", RequestID: info.ResponseHeader().Get(RequestIDHeader), err: c.classify(ctx, err)}
	}
	s, err := c.Monitor.Watch(ctx, req)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = s.Close() }()
	for {
		m, err := s.Receive()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fail(err)
		}
		if !each(m) {
			return nil
		}
	}
}

// Query opens a node's query with req and calls each with every message
// until the stream ends; it has the client's deadline, as a call does, so a
// node that never answers ends it. Its error is a *CallError as a call's is.
func (c *Client) Query(ctx context.Context, req *v1.QueryRequest, each func(*v1.QueryResponse) error) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	ctx, info := connect.NewClientContext(ctx)
	fail := func(err error) error {
		return &CallError{What: "query", RequestID: info.ResponseHeader().Get(RequestIDHeader), err: c.classify(ctx, err)}
	}
	s, err := c.Nodes.Query(ctx, req)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = s.Close() }()
	for {
		m, err := s.Receive()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fail(err)
		}
		if err := each(m); err != nil {
			return err
		}
	}
}

// noAnswerPrefix starts the message of a call the client's own deadline ended.
const noAnswerPrefix = "no answer from "

// NoAnswer reports whether err is a call that got no answer because the
// client's deadline ran out, as opposed to an answer the server sent: a
// server's refusal, even one of the unavailable kind, is not this.
func NoAnswer(err error) bool {
	return fault.KindOf(err) == fault.Unavailable && strings.HasPrefix(fault.Message(err), noAnswerPrefix)
}

// classify turns the error of a call into a fault error. An API error maps
// through the codes table. Anything else never reached an answer: a refused
// connection, a certificate the system does not trust, a deadline. Each is
// said in words, with the target but never with a key or a header.
//
// A deadline is told before anything else. The server learns the deadline from
// the request and may answer first, with a message of its own about an
// abandoned call; the person's own --timeout is what ran out, so that is what
// the line says, whichever side noticed first.
func (c *Client) classify(ctx context.Context, err error) error {
	var ce *connect.Error
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || (errors.As(err, &ce) && ce.Code() == connect.CodeDeadlineExceeded) {
		return fault.Wrap(fault.Unavailable, err, noAnswerPrefix+c.target+" within "+c.timeout.String()+" (see --timeout)")
	}
	if errors.As(err, &ce) && sentByServer(ce) {
		return remoteError(ce)
	}
	var (
		// Every failed verification is this error; what is inside it depends
		// on the system's verifier, and macOS gives a plain error for some
		// certificates it does not trust.
		verify *tls.CertificateVerificationError
		op     *net.OpError
	)
	switch {
	case errors.As(err, &verify):
		// Not Unavailable: trying again reaches the same certificate, so a
		// script must not retry; the trust (--ca-file) is changed first.
		return fault.Wrap(fault.Precondition, err, "refusing to connect to "+c.target+": its certificate is not trusted by "+c.trust+" ("+tlsReason(err)+")")
	case errors.As(err, &op):
		return fault.Wrap(fault.Unavailable, err, "cannot reach the server at "+c.target+": "+op.Err.Error()+"; "+c.reachHint())
	}
	if ce != nil && !sentByServer(ce) && errors.Is(err, io.ErrUnexpectedEOF) {
		// The connection ended inside a message (a proxy or the network cut
		// it): the server did not answer wrongly, it stopped answering, and
		// trying again may work, as for any connection that failed.
		return fault.Wrap(fault.Unavailable, err, "the connection to "+c.target+" ended before the answer was whole")
	}
	if ce != nil {
		return remoteError(ce)
	}
	return fault.Wrap(fault.Unavailable, err, "the call to "+c.target+" failed: "+err.Error())
}

// remoteError turns an API error into a fault error whose message says what
// the server's details add: the reason (STORAGE_SWITCHING, NOT_ONLINE, HELD,
// RETENTION_MINIMUM, ...) when the message does not start with it, and how long
// to wait before trying again when the server gave a delay. A person who reads
// only the line then knows whether to wait, to change something, or to stop.
// A code's general reason (NOT_FOUND, ...) is not written: it says no more
// than the code, which the exit status already tells.
func remoteError(ce *connect.Error) error {
	err := codes.FromConnect(ce)
	msg := fault.Message(err)
	reason, retry := ReasonOf(ce)
	// A message that already begins with its reason is not given it twice.
	if reason != "" && !codes.IsGeneral(reason) {
		// Some messages end with the reason in parentheses; the prefix says it,
		// so it is not said twice.
		msg = strings.TrimSuffix(msg, " ("+reason+")")
		if !strings.HasPrefix(msg, reason) {
			msg = reason + ": " + msg
		}
	}
	if retry > 0 {
		msg += " (try again in " + retry.Round(time.Second).String() + ")"
	}
	if msg == fault.Message(err) {
		return err
	}
	return fault.Wrap(fault.KindOf(err), ce, msg)
}

// reachHint is what to check when the server cannot be reached: for the local
// socket whether the server runs with this data directory, and for the
// network whether the address is right and the server listens there.
func (c *Client) reachHint() string {
	if strings.Contains(c.target, "://") {
		return "is the address right and the server listening there?"
	}
	dir := filepath.Dir(filepath.Dir(c.target))
	return "is nopacs-server serve running with this data directory? (nopacs-server serve --data-dir " + dir + ")"
}

// IsNotServed says whether an error is the server's answer that it does not
// serve the method called yet (UNIMPLEMENTED), as opposed to a refusal of what
// was asked.
func IsNotServed(err error) bool {
	var ce *connect.Error
	return errors.As(err, &ce) && ce.Code() == connect.CodeUnimplemented
}

// OrNotServed turns the server's answer that it does not serve a method yet
// (UNIMPLEMENTED) into one plain error that names what was asked and says that
// nothing was changed. Any other error passes as it is. Only code for methods
// the contract defines before a server serves them uses it, so a served method
// that answers UNIMPLEMENTED by mistake is still shown as the server worded it.
func OrNotServed(what string, err error) error {
	if err == nil || !IsNotServed(err) {
		return err
	}
	return fault.New(fault.Internal, what+": not served: this server does not serve it yet; nothing was changed")
}

// ReasonOf returns the reason and the retry delay an API error carries in its
// google.rpc.ErrorInfo and google.rpc.RetryInfo details, found anywhere in the
// chain of err: empty and zero for an error that carries none, or one from
// another domain than the server's.
func ReasonOf(err error) (reason string, retry time.Duration) {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return "", 0
	}
	if r, ok := codes.ReasonOfError(ce); ok && r.Domain == codes.Domain {
		reason = r.Reason
	}
	if d, ok := codes.RetryOfError(ce); ok {
		retry = d
	}
	return reason, retry
}

// Detail is what an API error found in the chain of an error says beyond
// its message: the code it was answered with, its google.rpc.ErrorInfo and
// its retry delay.
type Detail struct {
	// Code is the API code the server answered.
	Code connect.Code
	// Reason and Metadata are the ErrorInfo's, when it is of the server's
	// domain; Reason is empty and Metadata nil otherwise.
	Reason   string
	Metadata map[string]string
	// Retry is the RetryInfo's delay, zero for none.
	Retry time.Duration
	// Naming is the NamingFault detail of a refused naming rule: the field,
	// the byte offset, the fault and the fix, nil for an answer that has none
	// (another refusal, or a server older than the detail).
	Naming *v1.NamingFault
}

// Answered reports whether the chain of err holds an error the server sent
// (a refusal, with its code and details), as opposed to a call that got no
// answer: a connection refused or cut, a certificate, a deadline. A stream's
// error carries no request id, so this is how its refusal is told from
// silence.
func Answered(err error) bool {
	var ce *connect.Error
	return errors.As(err, &ce) && sentByServer(ce)
}

// sentByServer reports whether ce is an error the server sent, decoded from
// its answer, as opposed to one the client's transport made (a refused or cut
// connection, a certificate, a message cut short). The client marks both
// remote, so IsRemote alone cannot tell them apart; an error decoded from the
// wire has no cause, and every error the transport makes wraps the failure
// that caused it.
func sentByServer(ce *connect.Error) bool {
	return ce.IsRemote() && ce.Unwrap() == nil
}

// DetailOf returns the Detail of the API error found anywhere in the chain
// of err, and false when err holds no API error (a failure before an
// answer came: a connection, a certificate, a deadline of this program).
func DetailOf(err error) (Detail, bool) {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return Detail{}, false
	}
	d := Detail{Code: ce.Code()}
	if r, ok := codes.ReasonOfError(ce); ok && r.Domain == codes.Domain {
		d.Reason, d.Metadata = r.Reason, r.Metadata
	}
	if retry, ok := codes.RetryOfError(ce); ok {
		d.Retry = retry
	}
	if nf, ok := codes.NamingFaultOfError(ce); ok {
		d.Naming = nf
	}
	return d, true
}

// tlsReason is the short text of a certificate failure, without the long
// prefix the standard library puts in front of it.
func tlsReason(err error) string {
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var host x509.HostnameError
	switch {
	case errors.As(err, &unknown):
		return "signed by an unknown authority"
	case errors.As(err, &host):
		return "not valid for the address used"
	case errors.As(err, &invalid):
		return invalid.Error()
	}
	var verify *tls.CertificateVerificationError
	if errors.As(err, &verify) && verify.Err != nil {
		return verify.Err.Error()
	}
	return err.Error()
}
