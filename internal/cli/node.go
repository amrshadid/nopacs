// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/cli/pullwindow"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newNode builds the node noun.
func (a *app) newNode() *cobra.Command {
	return group("node", "Add, list, show, change, remove, try, query and retrieve from the archives a tenant pulls studies in from",
		`A node is another archive a tenant queries and pulls studies in from: a DICOM
peer asked by C-FIND, C-MOVE and C-GET, or a DICOMweb service asked by QIDO-RS
and WADO-RS. Every connection to it is resolved once and made only to an
address the installation's sender.destinations allows, the one list of where
outbound DICOM may go; TLS and a DICOMweb credential are set as on a sender.

What a node sends comes in through the tenant's own receiver, so routing,
de-identification, quarantine and checksums apply: a C-MOVE names the tenant's
DIMSE receiver (its AE title is the Move Destination, which the node's own
table must route to the receiver's host and port); a C-GET and a DICOMweb node
land each file through the tenant's receiver of type job. "node query" asks a
node, "node retrieve" pulls studies in as a job, and "job report" says what
arrived.

Adding, changing and removing a node need admin on the tenant, never a masked
key; showing and listing need reader; "node echo" needs operator.`,
		a.newNodeCreate(), a.newNodeList(), a.newNodeShow(), a.newNodeUpdate(), a.newNodeDelete(), a.newNodeEcho(),
		a.newQuery(), a.newRetrieve())
}

// nodeFlags are the flags that describe a node, for create and for update.
type nodeFlags struct {
	host, url, calledAET, callingAET, storeAET      string
	port                                            int64
	model, method                                   string
	authentication, username, headerName            string
	credEnv, credFile                               string
	credStdin                                       bool
	receiver                                        string
	maxAssociations                                 int64
	connectTimeout, responseTimeout                 string
	tlsCAFile, tlsCertificate, tlsPrivateKey, tlsSN string
	noTLS                                           bool
	allowIdentified                                 bool
	pull                                            nodePullFlags
}

// The flags of each type, so a command that mixes them is refused before
// anything is sent.
var (
	dimseNodeFlags = []string{"host", "port", "called-aet", "calling-aet", "model", "method", "store-aet"}
	webNodeFlags   = []string{"url", "authentication", "username", "header-name", "credential-env", "credential-file", "credential-stdin"}
)

// nodeFieldFlags is the flag of each field of a node the server can name in a
// refusal, so the command line answers with what was typed. Keep it with the
// flags below: a test walks it to the flags of both commands.
var nodeFieldFlags = fieldFlags{
	"receiver": {"receiver"}, "allow_identified": {"allow-identified"}, "max_associations": {"max-associations"},
	"connect_timeout": {"connect-timeout"}, "response_timeout": {"response-timeout"},
	"pull_windows": {"pull-window"}, "pull_time_zone": {"pull-time-zone"},
	"max_bytes_per_second": {"max-bytes-per-second"}, "max_studies_per_hour": {"max-studies-per-hour"},
	"dimse.host": {"host"}, "dimse.port": {"port"}, "dimse.called_ae_title": {"called-aet"}, "dimse.calling_ae_title": {"calling-aet"},
	"dimse.model": {"model"}, "dimse.method": {"method"}, "dimse.store_ae_title": {"store-aet"},
	"dicomweb.url": {"url"}, "dicomweb.authentication": {"authentication"}, "dicomweb.username": {"username"},
	"dicomweb.header_name": {"header-name"},
	"dicomweb.credential":  {"credential-env", "credential-file", "credential-stdin"}, //nolint:gosec // G101: flag names, not a credential.
}

// add registers the flags on a command.
func (f *nodeFlags) add(cmd *cobra.Command, forUpdate bool) {
	fl := cmd.Flags()
	setFieldFlags(cmd, "node", nodeFieldFlags)
	fl.StringVar(&f.host, "host", "", "dimse: the node's host name or address")
	fl.Int64Var(&f.port, "port", 0, "dimse: the node's TCP port")
	fl.StringVar(&f.calledAET, "called-aet", "", "dimse: the node's AE title: 1 to 16 printable characters")
	fl.StringVar(&f.callingAET, "calling-aet", "", "dimse: the AE title the server calls the node with")
	fl.StringVar(&f.model, "model", "", "dimse: the information model queries are asked in: study-root (default) or patient-root")
	_ = cmd.RegisterFlagCompletionFunc("model", cobra.FixedCompletions([]string{"study-root", "patient-root"}, cobra.ShellCompDirectiveNoFileComp))
	fl.StringVar(&f.method, "method", "", "dimse: how studies are pulled in: move (C-MOVE to the tenant's DIMSE receiver, the default) or get (C-GET, landed through a receiver of type job)")
	_ = cmd.RegisterFlagCompletionFunc("method", cobra.FixedCompletions([]string{"move", "get"}, cobra.ShellCompDirectiveNoFileComp))
	fl.StringVar(&f.storeAET, "store-aet", "", "dimse: the AE title the node calls the receiver with when it sends a C-MOVE's files; default its --called-aet")
	fl.StringVar(&f.url, "url", "", "dicomweb: the base URL of the node's DICOMweb service, such as https://pacs2.lab.example/dicom-web")
	fl.StringVar(&f.authentication, "authentication", "", "dicomweb: how requests prove who sends them: "+strings.Join(enumNames(v1.StowAuthentication_name, stowAuthPrefix), ", "))
	_ = cmd.RegisterFlagCompletionFunc("authentication", cobra.FixedCompletions(enumNames(v1.StowAuthentication_name, stowAuthPrefix), cobra.ShellCompDirectiveNoFileComp))
	fl.StringVar(&f.username, "username", "", "dicomweb: the user name of basic authentication; it is not a secret")
	fl.StringVar(&f.headerName, "header-name", "", "dicomweb: the header field that carries the credential with --authentication header")
	fl.StringVar(&f.credEnv, "credential-env", "", "dicomweb: name of the environment variable that holds the credential")
	fl.StringVar(&f.credFile, "credential-file", "", "dicomweb: path of a file, readable only by you, that holds the credential")
	fl.BoolVar(&f.credStdin, "credential-stdin", false, "dicomweb: read the credential from standard input, up to its end")
	fl.StringVar(&f.receiver, "receiver", "", "the tenant's receiver the node's files come in through: a DIMSE receiver for --method move, a receiver of type job for --method get and a dicomweb node")
	fl.BoolVar(&f.allowIdentified, "allow-identified", false, "let the node land its files through a receiver that archives as received, which keeps the node's original values; needs admin on the installation, never a masked key (--allow-identified=false clears it)")
	fl.Int64Var(&f.maxAssociations, "max-associations", 0, "the most associations or requests a retrieve holds open to the node at once, one study each, from 1 to 16 (default 2)")
	fl.StringVar(&f.connectTimeout, "connect-timeout", "", "how long to wait for a connection, the TLS handshake and an association: a number and s, m, h, d or w, from 1s to 5m (default 30s)")
	fl.StringVar(&f.responseTimeout, "response-timeout", "", "how long to wait for one answer of the node: a number and s, m, h, d or w, from 5s to 1h (default 5m)")
	f.pull.add(cmd, forUpdate)
	fl.StringVar(&f.tlsCAFile, "tls-ca-file", "", "the name of the PEM file of authorities the node's certificate must chain to, in the tenant's TLS directory on the server; required for a dimse node with TLS")
	fl.StringVar(&f.tlsCertificate, "tls-certificate-file", "", "the name of the PEM certificate chain the server shows the node, in the tenant's TLS directory")
	fl.StringVar(&f.tlsPrivateKey, "tls-private-key-file", "", "the name of that certificate's private key file, in the tenant's TLS directory")
	fl.StringVar(&f.tlsSN, "tls-server-name", "", "the name the node's certificate must be issued for, when it is not the node's host")
	if forUpdate {
		fl.BoolVar(&f.noTLS, "no-tls", false, "turn TLS off")
	}
	cmd.MarkFlagsMutuallyExclusive("credential-env", "credential-file", "credential-stdin")
}

// credential reads a DICOMweb node's credential from the source the flags
// name, never from an argument (readStowCredential's rules).
func (a *app) nodeCredential(f *nodeFlags) (string, error) {
	return a.readStowCredential(&senderFlags{credEnv: f.credEnv, credFile: f.credFile, credStdin: f.credStdin})
}

// node builds the node the flags describe, the credential apart, and the
// mask path of each field given. typ is the node's type: "dimse" or
// "dicomweb", from the flags on create, from the stored node on update.
func (f *nodeFlags) node(cmd *cobra.Command, name, typ string) (*v1.Node, []string, error) {
	fl := cmd.Flags()
	dimse, web := changedAny(cmd, dimseNodeFlags), changedAny(cmd, webNodeFlags)
	switch {
	case dimse && web:
		return nil, nil, fault.New(fault.Invalid, "a node is dimse or dicomweb, not both: --host, --port, --called-aet, --calling-aet, --model, --method and --store-aet are a dimse node's; --url, --authentication, --username, --header-name and the credential flags a dicomweb node's")
	case typ == "dimse" && web, typ == "dicomweb" && dimse:
		return nil, nil, fault.New(fault.Invalid, "the node is "+typ+": its flags are the "+typ+" ones")
	case typ == "" && web:
		typ = "dicomweb"
	case typ == "":
		typ = "dimse"
	}
	n := &v1.Node{Name: name}
	dm, wm := &v1.DimseNode{}, &v1.DicomwebNode{}
	if typ == "dicomweb" {
		n.Type = &v1.Node_Dicomweb{Dicomweb: wm}
	} else {
		n.Type = &v1.Node_Dimse{Dimse: dm}
	}
	var paths []string
	touch := func(flag, path string) bool {
		if fl.Changed(flag) {
			paths = append(paths, path)
			return true
		}
		return false
	}
	var err error
	if touch("receiver", "receiver") {
		n.Receiver = f.receiver
	}
	if touch("allow-identified", "allow_identified") {
		n.AllowIdentified = f.allowIdentified
	}
	if touch("max-associations", "max_associations") {
		if n.MaxAssociations, err = boundedInt32("max-associations", f.maxAssociations, 1, 16); err != nil {
			return nil, nil, err
		}
	}
	if touch("connect-timeout", "connect_timeout") {
		if n.ConnectTimeout, err = parseDuration("connect-timeout", f.connectTimeout); err != nil {
			return nil, nil, err
		}
	}
	if touch("response-timeout", "response_timeout") {
		if n.ResponseTimeout, err = parseDuration("response-timeout", f.responseTimeout); err != nil {
			return nil, nil, err
		}
	}
	if err := f.pull.set(n, touch); err != nil {
		return nil, nil, err
	}
	if touch("host", "dimse.host") {
		dm.Host = f.host
	}
	if touch("port", "dimse.port") {
		if dm.Port, err = boundedInt32("port", f.port, 1, 65535); err != nil {
			return nil, nil, err
		}
	}
	if touch("called-aet", "dimse.called_ae_title") {
		dm.CalledAeTitle = f.calledAET
	}
	if touch("calling-aet", "dimse.calling_ae_title") {
		dm.CallingAeTitle = f.callingAET
	}
	if touch("model", "dimse.model") {
		if dm.Model, err = parseEnum[v1.NodeModel]("model", f.model, v1.NodeModel_name, "NODE_MODEL_"); err != nil {
			return nil, nil, err
		}
	}
	if touch("method", "dimse.method") {
		switch f.method {
		case "move":
			dm.Method = v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_MOVE
		case "get":
			dm.Method = v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_GET
		default:
			return nil, nil, fault.New(fault.Invalid, fmt.Sprintf("--method %q is not move or get", output.Clean(f.method)))
		}
	}
	if touch("store-aet", "dimse.store_ae_title") {
		dm.StoreAeTitle = f.storeAET
	}
	if touch("url", "dicomweb.url") {
		wm.Url = f.url
	}
	if touch("authentication", "dicomweb.authentication") {
		if wm.Authentication, err = parseEnum[v1.StowAuthentication]("authentication", f.authentication, v1.StowAuthentication_name, stowAuthPrefix); err != nil {
			return nil, nil, err
		}
	}
	if touch("username", "dicomweb.username") {
		wm.Username = f.username
	}
	if touch("header-name", "dicomweb.header_name") {
		wm.HeaderName = f.headerName
	}
	if changedAny(cmd, []string{"credential-env", "credential-file", "credential-stdin"}) {
		paths = append(paths, "dicomweb.credential")
	}
	if changedAny(cmd, senderTLSFlags) {
		t := &v1.SenderTls{CaFile: f.tlsCAFile, CertificateFile: f.tlsCertificate, PrivateKeyFile: f.tlsPrivateKey, ServerName: f.tlsSN}
		if typ == "dicomweb" {
			wm.Tls = t
		} else {
			dm.Tls = t
		}
		paths = append(paths, typ+".tls")
	}
	if f.noTLS {
		paths = append(paths, typ+".tls")
	}
	return n, paths, nil
}

// nodeTarget says where a node is and how its studies come in.
func nodeTarget(n *v1.Node) (where, how string) {
	if d := n.GetDimse(); d != nil {
		method := "move"
		if d.GetMethod() == v1.NodeRetrieveMethod_NODE_RETRIEVE_METHOD_GET {
			method = "get"
		}
		return output.Clean(d.GetCalledAeTitle()) + " at " + output.Clean(d.GetHost()) + ":" + strconv.Itoa(int(d.GetPort())), "dimse, " + method
	}
	return output.Clean(output.PeerURL(n.GetDicomweb().GetUrl(), n.GetDicomweb().GetUrlWithheld())), "dicomweb, wado"
}

// nodeDetails lists one node as labeled values.
func (a *app) nodeDetails(n *v1.Node) []output.Pair {
	where, how := nodeTarget(n)
	pairs := []output.Pair{
		{Label: "Name", Value: output.Clean(n.GetName())},
		{Label: "Node", Value: where},
		{Label: "Type and retrieve", Value: how},
		{Label: "Receiver", Value: output.Clean(n.GetReceiver())},
		{Label: "Allow identified", Value: yesNo(n.GetAllowIdentified())},
		{Label: "Max associations", Value: strconv.Itoa(int(n.GetMaxAssociations()))},
		{Label: "Connect timeout", Value: n.GetConnectTimeout().AsDuration().String()},
		{Label: "Response timeout", Value: n.GetResponseTimeout().AsDuration().String()},
		{Label: "Pulls studies", Value: output.Clean(pullwindow.Describe(n))},
		{Label: "Pull rate", Value: pullRateText(n)},
	}
	if d := n.GetDimse(); d != nil {
		model := "study root"
		if d.GetModel() == v1.NodeModel_NODE_MODEL_PATIENT_ROOT {
			model = "patient root"
		}
		pairs = append(pairs, output.Pair{Label: "Calling AE title", Value: output.Clean(d.GetCallingAeTitle())},
			output.Pair{Label: "Model", Value: model}, output.Pair{Label: "Store AE title", Value: output.Dash(output.Clean(d.GetStoreAeTitle()))},
			output.Pair{Label: "TLS", Value: tlsText(d.GetTls())})
	}
	if w := n.GetDicomweb(); w != nil {
		auth := strings.ToLower(strings.TrimPrefix(w.GetAuthentication().String(), stowAuthPrefix))
		if w.GetCredentialSet() {
			auth += ", a credential is held"
		}
		pairs = append(pairs, output.Pair{Label: "Authentication", Value: auth}, output.Pair{Label: "TLS", Value: tlsText(w.GetTls())})
	}
	pairs = append(pairs, output.Pair{Label: "Added", Value: a.when(n.GetCreateTime())}, output.Pair{Label: "Changed", Value: a.when(n.GetUpdateTime())})
	return append(pairs, a.verboseOnly("Etag", n.GetEtag())...)
}

// tlsText says a node's TLS settings in a few words.
func tlsText(t *v1.SenderTls) string {
	if t == nil {
		return "-"
	}
	out := "CA " + output.Dash(output.Clean(t.GetCaFile()))
	if t.GetCertificateFile() != "" {
		out += ", certificate " + output.Clean(t.GetCertificateFile())
	}
	return out
}

// nodeOut writes a node and the warnings its change found.
func (a *app) nodeOut(w io.Writer, n *v1.Node, warnings []string) error {
	if err := output.Details(w, a.style(), a.nodeDetails(n)); err != nil {
		return err
	}
	for _, s := range warnings {
		if _, err := fmt.Fprintf(w, "warning: %s\n", output.Clean(s)); err != nil {
			return err
		}
	}
	return nil
}

// newNodeCreate builds "node create".
func (a *app) newNodeCreate() *cobra.Command {
	var idempotencyKey string
	var f nodeFlags
	var testOnly, existsOk bool
	cmd := &cobra.Command{
		Use:     "create <tenant> <name> --receiver NAME (--host H --port P --called-aet AE --calling-aet AE | --url URL --authentication A)",
		Aliases: []string{"add"},
		Short:   "Add a node: a DICOM peer or a DICOMweb service the tenant pulls studies in from",
		Long: `Add a node. A DICOM peer takes --host, --port, --called-aet and --calling-aet,
with --model (study-root, the default, or patient-root) and --method (move, the
default, or get). A DICOMweb service takes --url and --authentication, and a
credential from --credential-env, --credential-file or --credential-stdin,
never an argument. --receiver names the tenant's receiver the node's files come
in through: a DIMSE receiver for move, a receiver of type job for get and for a
DICOMweb node. A receiver that archives as received, with no profile, takes a
node's files only with --allow-identified, which an admin on the installation
sets.

--pull-window says when studies may be pulled from the node, --pull-time-zone in
which zone, and --max-bytes-per-second (a DICOMweb service) or
--max-studies-per-hour (a DICOM peer) how fast. Outside its windows a study not
yet begun waits, its job saying until when; a query and an echo are answered at
any time.

The server checks the host and port against sender.destinations, and says, as
a warning, when the receiver would refuse what the node sends (its callers do
not admit the node's store AE title). The node's own table must route the
receiver's AE title to the receiver's host and port, which the server cannot
check.`,
		Example: `  nopacs node create lab1 pacs --host pacs.lab.example --port 104 --called-aet PACS --calling-aet NOPACS --receiver scanner
  nopacs node create lab1 pacs-get --host pacs.lab.example --port 104 --called-aet PACS --calling-aet NOPACS --method get --receiver pulled
  nopacs node create lab1 cloud --url https://dicom.example/dicom-web --authentication bearer --credential-env CLOUD_TOKEN --receiver pulled`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			n, _, err := f.node(cmd, args[1], "")
			if err != nil {
				return err
			}
			if w := n.GetDicomweb(); w != nil {
				if w.Credential, err = a.nodeCredential(&f); err != nil {
					return err
				}
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreateNodeResponse, error) {
				return c.Nodes.CreateNode(ctx, &v1.CreateNodeRequest{IdempotencyKey: idempotencyKey, Tenant: args[0], Node: n, ValidateOnly: testOnly})
			})
			if !testOnly {
				res, err = existsOK(ctx, cmd, res, err, existsOk, n, func(ctx context.Context) (*v1.CreateNodeResponse, *v1.Node, error) {
					got, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetNodeResponse, error) {
						return c.Nodes.GetNode(ctx, &v1.GetNodeRequest{Tenant: args[0], Name: args[1]})
					})
					return &v1.CreateNodeResponse{Node: got.GetNode()}, got.GetNode(), err
				})
			}
			if err != nil {
				return err
			}
			if testOnly {
				return a.nodeTestOnlyOut(res, res.GetNode(), res.GetWarnings(), res.GetTest(), args[0])
			}
			if err := messageOut(a, res, func(w io.Writer) error { return a.nodeOut(w, res.GetNode(), res.GetWarnings()) }); err != nil {
				return err
			}
			a.next(nextAfterNode(args[0], res.GetNode()))
			return nil
		}),
	}
	f.add(cmd, false)
	_ = cmd.MarkFlagRequired("receiver")
	addTestOnly(cmd, &testOnly, "try the node (an echo, then for a DICOM peer a C-FIND that matches nothing and asks for nothing naming a patient)", false)
	addIdempotencyKeyFlag(cmd, &idempotencyKey)
	addExistsOK(cmd, &existsOk, "the credential")
	return cmd
}

// nodeTestOnlyOut prints the answer of an add or a change asked with
// --test-only: the node as it would be, its warnings and its try's steps,
// and exits 1 when a step failed.
func (a *app) nodeTestOnlyOut(res proto.Message, n *v1.Node, warnings []string, test *v1.NodeTest, tenantName string) error {
	what := fmt.Sprintf("node %s of tenant %s", output.Clean(n.GetName()), output.Clean(tenantName))
	if err := messageOut(a, res, func(w io.Writer) error {
		if err := testOnlyHeader(w, what); err != nil {
			return err
		}
		if err := a.nodeOut(w, unsaved(n), warnings); err != nil {
			return err
		}
		return a.nodeTestTable(w, test)
	}); err != nil {
		return err
	}
	return testOnlyFailed(test.GetPassed(), refusedCause(test.GetDestinationRefused(), test.GetUnreachable()), what)
}

// newNodeList builds "node list".
func (a *app) newNodeList() *cobra.Command {
	var l listFlags
	cmd := &cobra.Command{
		Use:     "list <tenant>",
		Short:   "List a tenant's nodes, by name",
		Long:    `List a tenant's nodes, each with where it is, how its studies come in and the receiver they come in through.`,
		Example: "  nopacs node list lab1",
		Args:    exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			ns, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.Node, string, error) {
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListNodesResponse, error) {
					return c.Nodes.ListNodes(ctx, &v1.ListNodesRequest{Tenant: args[0], PageSize: size, PageToken: token})
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetNodes(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "nodes", ns, more, func() error {
				rows := make([][]string, 0, len(ns))
				for _, n := range ns {
					where, how := nodeTarget(n)
					rows = append(rows, []string{output.Clean(n.GetName()), where, how, output.Clean(n.GetReceiver())})
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"NAME", "NODE", "TYPE", "RECEIVER"}, rows)
				})
			})
		}),
	}
	l.add(cmd)
	return cmd
}

// newNodeShow builds "node show".
func (a *app) newNodeShow() *cobra.Command {
	return &cobra.Command{
		Use:     "show <tenant> <name>",
		Short:   "Show one node; never its credential",
		Long:    `Show one node of the tenant: where it is, how its studies come in, its receiver, bounds and TLS, and whether a credential is held (never the credential).`,
		Example: "  nopacs node show lab1 pacs",
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetNodeResponse, error) {
				return c.Nodes.GetNode(ctx, &v1.GetNodeRequest{Tenant: args[0], Name: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error { return output.Details(w, a.style(), a.nodeDetails(res.GetNode())) })
		}),
	}
}

// newNodeUpdate builds "node update".
func (a *app) newNodeUpdate() *cobra.Command {
	var ifMatch string
	var f nodeFlags
	var testOnly bool
	cmd := &cobra.Command{
		Use:   "update <tenant> <name> [flags]",
		Short: "Change a node's fields; only the flags given change",
		Long: `Change the fields of a node that the flags name; every other field stays. A
change of a DICOMweb node's --url or --authentication gives its credential too,
so a credential is never sent where it was not given for. --no-tls turns TLS
off. --pull-window replaces every window the node has, and --no-pull-windows
removes them; either acts at once on the studies that wait.`,
		Example: `  nopacs node update lab1 pacs --port 11112
  nopacs node update lab1 pacs --pull-window "mon-fri 19:00-06:00" --pull-window "sat,sun 00:00-24:00" --pull-time-zone Europe/Paris
  nopacs node update lab1 cloud --url https://dicom2.example/dicom-web --authentication bearer --credential-env CLOUD_TOKEN`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			cur, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetNodeResponse, error) {
				return c.Nodes.GetNode(ctx, &v1.GetNodeRequest{Tenant: args[0], Name: args[1]})
			})
			if err != nil {
				return err
			}
			typ := "dimse"
			if cur.GetNode().GetDicomweb() != nil {
				typ = "dicomweb"
			}
			n, paths, err := f.node(cmd, args[1], typ)
			if err != nil {
				return err
			}
			if len(paths) == 0 {
				return fault.New(fault.Invalid, "name at least one field to change")
			}
			if w := n.GetDicomweb(); w != nil {
				if w.Credential, err = a.nodeCredential(&f); err != nil {
					return err
				}
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.UpdateNodeResponse, error) {
				return c.Nodes.UpdateNode(ctx, &v1.UpdateNodeRequest{Etag: ifMatch, Tenant: args[0], Node: n, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}, ValidateOnly: testOnly})
			})
			if err != nil {
				return err
			}
			if testOnly {
				return a.nodeTestOnlyOut(res, res.GetNode(), res.GetWarnings(), res.GetTest(), args[0])
			}
			return messageOut(a, res, func(w io.Writer) error { return a.nodeOut(w, res.GetNode(), res.GetWarnings()) })
		}),
	}
	f.add(cmd, true)
	addTestOnly(cmd, &testOnly, "try the node as the change would leave it", false)
	addIfMatchFlag(cmd, &ifMatch)
	return cmd
}

// newNodeDelete builds "node delete".
func (a *app) newNodeDelete() *cobra.Command {
	var cf confirmFlags
	cmd := &cobra.Command{
		Use:     "delete <tenant> <name> [--yes | --dry-run]",
		Aliases: []string{"remove"},
		Short:   "Remove a node and its credential",
		Long: `Remove a node and its sealed credential, which cannot be given back: adding
the node again needs the credential again. A retrieve job of the node that has
not ended is refused: cancel it first. What was pulled in stays.

On a terminal the command asks for the node's name to be typed again; --yes
skips the question, and without a terminal --yes is required (exit 2
otherwise, nothing sent). --dry-run says what it would do and sends nothing.`,
		Example: `  nopacs node delete lab1 pacs --dry-run
  nopacs node delete lab1 pacs --yes`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if ok, err := a.gate(cf, "the name of node", args[1], "removed",
				fmt.Sprintf("remove node %q of tenant %q and its credential; what was pulled in stays", output.Clean(args[1]), output.Clean(args[0]))); !ok {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.DeleteNodeResponse, error) {
				return c.Nodes.DeleteNode(ctx, &v1.DeleteNodeRequest{Tenant: args[0], Name: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				_, err := fmt.Fprintf(w, "node %s removed\n", output.Clean(res.GetNode().GetName()))
				return err
			})
		}),
	}
	cf.add(cmd)
	return cmd
}

// newNodeEcho builds "node echo".
func (a *app) newNodeEcho() *cobra.Command {
	return &cobra.Command{
		Use:   "echo <tenant> <name>",
		Short: "Try a node: a C-ECHO, or a QIDO-RS search for one study",
		Long: `Try a node through the server: a DICOM peer is sent a C-ECHO on an association
of its own, a DICOMweb service is asked a QIDO-RS search for one study. A node
that does not answer is a result, said in words: the command exits 9 when the node
could not be reached (the words say whether it refused the connection or did not
answer in time) and 1 for any other failure.`,
		Example: "  nopacs node echo lab1 pacs",
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.EchoNodeResponse, error) {
				return c.Nodes.EchoNode(ctx, &v1.EchoNodeRequest{Tenant: args[0], Name: args[1]})
			})
			if err != nil {
				return err
			}
			if err := messageOut(a, res, func(w io.Writer) error {
				if res.GetAnswered() {
					_, err := fmt.Fprintf(w, "node %s answered in %s\n", output.Clean(args[1]), res.GetElapsed().AsDuration())
					return err
				}
				_, err := fmt.Fprintf(w, "node %s did not answer: %s\n", output.Clean(args[1]), output.Clean(res.GetPhrase()))
				return err
			}); err != nil {
				return err
			}
			if !res.GetAnswered() {
				return testFailure(unreachableCause(res.GetUnreachable()), fmt.Sprintf("node %s of tenant %s did not answer: %s", output.Clean(args[1]), output.Clean(args[0]), output.Clean(res.GetPhrase())))
			}
			return nil
		}),
	}
}
