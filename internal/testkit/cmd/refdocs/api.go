// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	_ "github.com/amrshadid/nopacs/gen/nopacs/v1" // Registers the contract's descriptors.
)

// apiPackage is the contract's protobuf package, in the paths of every method.
const apiPackage = "nopacs.v1"

// apiIntro is the part of the API page that a person writes: how the API is
// used. The tables after it are made from the contract. Every command and
// request in it was run against a server.
const apiIntro = "This page lists every service and method of the API, made from the contract in `api/proto/nopacs/v1`: its\n" +
	"paths, whether it streams, the role it needs and what it does. The contract's own comments, which this page\n" +
	"quotes the first sentence of, also say what each method writes to the audit log and which errors it can answer.\n\n" +
	"## How to call the API\n\n" +
	"**One port, three protocols.** The server's API port speaks gRPC, gRPC-web and Connect (JSON or protobuf over\n" +
	"plain HTTP/1.1) on the same paths, so use the simplest your caller has: `curl` and shell scripts post JSON to\n" +
	"the Connect path, a program with a gRPC library uses gRPC, a browser uses Connect or gRPC-web. The path of a\n" +
	"method is `/nopacs.v1.<Service>/<Method>`: it is the gRPC path, and the Connect request is a `POST` to the\n" +
	"same path. An overview of what holds for every method is in [the API overview](../api/overview.md).\n\n" +
	"**The key.** A request over the network carries a key in a header, `Authorization: Bearer nopacs_<id>_<secret>`.\n" +
	"A key holds grants, and each grant gives a role on one tenant or on the installation; the role a method needs is\n" +
	"in the tables below ([the security model](../concepts/security.md) says what each role may do). A request on the\n" +
	"server's local socket carries no key: its caller is the operating system user that runs the server, who is admin\n" +
	"everywhere.\n\n" +
	"**TLS.** The server serves the network over TLS. A server on a loopback address (`127.0.0.1`, `::1`) may serve\n" +
	"without it, which is for trying it on one machine; a key is never sent in clear to another machine. A server\n" +
	"with a private certificate authority is reached by trusting that authority's certificate (`--cacert` in `curl`,\n" +
	"`-cacert` in `grpcurl`, `--ca-file` in `nopacs`).\n\n" +
	"**Request ids.** Every answer, success or error, carries the header `Nopacs-Request-Id`. The same id is in the\n" +
	"server's log and in the request's audit entry: quote it when you report a problem.\n\n" +
	"**Errors and reasons.** A failure has a kind, which decides its code (`NOT_FOUND`, `PERMISSION_DENIED`, ...), and a\n" +
	"detail with a fixed reason word where the failure is one of the named cases. The codes are in [error kinds and\n" +
	"codes](errors.md), and how to read a reason and a retry delay in code is in [Reasons and retry\n" +
	"delays](../api/errors.md).\n\n" +
	"**Paging.** A list method takes `page_size` (100 by default, at most 1000) and `page_token`, and answers\n" +
	"`next_page_token`; an empty one ends the list. There is no offset, and a token is good only with the request it\n" +
	"came from.\n\n" +
	"**JSON.** Field names are lower camel case (`pageSize`), enum values are their full names, and a 64-bit number is\n" +
	"a string.\n\n" +
	"### One method, four ways\n\n" +
	"`AccessService/WhoAmI` answers who the key is and what it may do; any key may call it. Each of these was run\n" +
	"against a server on `127.0.0.1:8443` started without TLS for the try (`nopacs-server serve --listen\n" +
	"127.0.0.1:8443`), with the key in the variable `NOPACS_KEY`. Replace the address with your server's, `https://`\n" +
	"and its certificate authority included.\n\n" +
	"With `grpcurl`, which is told the contract's files because the server does not offer gRPC reflection (`-plaintext`\n" +
	"is for a server without TLS; with TLS, `-cacert ca.pem` stands in for a private authority):\n\n" +
	"```sh\n" +
	"grpcurl -plaintext -import-path api/proto -proto nopacs/v1/access.proto \\\n" +
	"  -H \"Authorization: Bearer $NOPACS_KEY\" -d '{}' 127.0.0.1:8443 nopacs.v1.AccessService/WhoAmI\n" +
	"```\n\n" +
	"![grpcurl calling WhoAmI with a reader's key, and the answer](../images/screens/api-grpcurl.svg)\n\n" +
	"With `curl`, the Connect protocol and JSON (over TLS, `https://` and `--cacert ca.pem`):\n\n" +
	"```sh\n" +
	"curl -s http://127.0.0.1:8443/nopacs.v1.AccessService/WhoAmI \\\n" +
	"  -H \"Authorization: Bearer $NOPACS_KEY\" -H 'Content-Type: application/json' -d '{}'\n" +
	"```\n\n" +
	"![curl calling WhoAmI with a reader's key, and the JSON answer](../images/screens/api-curl.svg)\n\n" +
	"With the Python client (gRPC; [the clients](../api/clients.md)):\n\n" +
	"```python\n" +
	"import os\n" +
	"import nopacs\n" +
	"from nopacs.v1 import access_pb2\n\n" +
	"with nopacs.Client(\"127.0.0.1:8443\", os.environ[\"NOPACS_KEY\"], tls=False) as client:\n" +
	"    print(client.access.WhoAmI(access_pb2.WhoAmIRequest()))\n" +
	"```\n\n" +
	"With the TypeScript client (Connect):\n\n" +
	"```ts\n" +
	"import { createNopacsClient } from \"nopacs\";\n\n" +
	"const nopacs = createNopacsClient({ baseUrl: \"http://127.0.0.1:8443\", key: process.env.NOPACS_KEY });\n" +
	"console.log(await nopacs.access.whoAmI({}));\n" +
	"```\n\n" +
	"**Not on this page.** DICOMweb (`/tenants/<tenant>/dicom-web`, [DICOMweb](../api/dicomweb.md)), the FHIR\n" +
	"ImagingStudy feed ([FHIR](../use/fhir.md)), the MCP server ([AI assistants over MCP](../use/mcp.md)), the download\n" +
	"links ([links](../use/links.md)), the download package links ([packages](../use/packages.md)), the DICOMweb root of a study link ([study links](../use/study-links.md)) and the health service ([Is the server up](../operate/health.md)) are served\n" +
	"beside this API and are not methods of the contract.\n"

// protoComments holds the comments of one proto file that the generated Go
// descriptors do not keep: the one above each service and above each method.
type protoComments struct {
	// service maps a service's name to its comment lines.
	service map[string][]string
	// method maps "Service/Method" to its comment lines.
	method map[string][]string
}

var (
	serviceLine = regexp.MustCompile(`^service (\w+) \{`)
	rpcLine     = regexp.MustCompile(`^\s*rpc (\w+)\(`)
)

// parseProtoComments reads the comment block directly above each service and
// rpc of a proto file's text. A blank line ends a block, so a comment that
// floats free of a declaration is attached to nothing.
func parseProtoComments(text string) protoComments {
	out := protoComments{service: map[string][]string{}, method: map[string][]string{}}
	var block []string
	current := ""
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "//"):
			block = append(block, strings.TrimPrefix(strings.TrimPrefix(line, "//"), " "))
			continue
		case serviceLine.MatchString(line):
			current = serviceLine.FindStringSubmatch(line)[1]
			out.service[current] = block
		case rpcLine.MatchString(line):
			out.method[current+"/"+rpcLine.FindStringSubmatch(line)[1]] = block
		}
		block = nil
	}
	return out
}

// firstSentence returns the first sentence of a comment: the text of its first
// paragraph up to the first full stop that ends a word, with the lines joined.
func firstSentence(comment []string) string {
	var para []string
	for _, l := range comment {
		if strings.TrimSpace(l) == "" {
			break
		}
		para = append(para, strings.TrimSpace(l))
	}
	text := strings.Join(para, " ")
	for i := 0; i < len(text); i++ {
		if text[i] != '.' || (i+1 < len(text) && text[i+1] != ' ') {
			continue
		}
		head := text[:i]
		if strings.HasSuffix(head, "e.g") || strings.HasSuffix(head, "i.e") {
			continue
		}
		return text[:i+1]
	}
	return text
}

// longSentence is the length past which a method's first sentence is cut for
// the table: the contract's sentences run on with semicolons and lists.
const longSentence = 180

// shorten cuts a sentence longer than longSentence at its first colon or
// semicolon (or, with none, at its last comma before the limit) and closes it
// with a full stop, so a table row stays a line a person reads at a glance;
// the contract's comment has the rest.
func shorten(s string) string {
	if len(s) <= longSentence {
		return s
	}
	if i := strings.IndexAny(s, ":;"); i > 30 && i <= longSentence {
		return strings.TrimRight(s[:i], ",") + "."
	}
	if i := strings.LastIndex(s[:longSentence], ", "); i > 30 {
		return s[:i] + "."
	}
	return s[:strings.LastIndex(s[:longSentence], " ")] + " ..."
}

// roleOf returns the "Role:" paragraph of a method's comment: the text after
// the word up to the next labeled paragraph or blank line, the lines joined,
// without its closing full stop.
func roleOf(comment []string) (string, bool) {
	for i, l := range comment {
		if !strings.HasPrefix(l, "Role:") {
			continue
		}
		parts := []string{strings.TrimSpace(strings.TrimPrefix(l, "Role:"))}
		for _, next := range comment[i+1:] {
			t := strings.TrimSpace(next)
			if t == "" || strings.HasPrefix(t, "Audit:") || strings.HasPrefix(t, "Errors:") {
				break
			}
			parts = append(parts, t)
		}
		return strings.TrimSuffix(strings.Join(parts, " "), "."), true
	}
	return "", false
}

// notServed reads the methods and services api/not-served.txt lists, which
// the server answers UNIMPLEMENTED.
func notServed(root string) (map[string]bool, error) {
	text, err := os.ReadFile(filepath.Join(root, "api", "not-served.txt"))
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, l := range strings.Split(string(text), "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "#") {
			out[l] = true
		}
	}
	return out, nil
}

// streaming says in a word which side of a method streams.
func streaming(m protoreflect.MethodDescriptor) string {
	switch {
	case m.IsStreamingClient() && m.IsStreamingServer():
		return "both ways"
	case m.IsStreamingServer():
		return "server"
	case m.IsStreamingClient():
		return "client"
	}
	return "no"
}

// renderAPI writes the page's introduction and one table per service, from
// the generated descriptors (the services, methods and streaming) and the
// proto files' comments (the purposes and the roles). It refuses a service or
// method the comments do not describe, and a method with no role line, so the
// page cannot list one it knows nothing of.
func renderAPI(root string) (string, error) {
	pending, err := notServed(root)
	if err != nil {
		return "", err
	}
	var files []protoreflect.FileDescriptor
	protoregistry.GlobalFiles.RangeFilesByPackage(apiPackage, func(fd protoreflect.FileDescriptor) bool {
		files = append(files, fd)
		return true
	})
	sort.Slice(files, func(i, j int) bool { return files[i].Path() < files[j].Path() })

	var b strings.Builder
	b.WriteString(apiIntro)
	b.WriteString("\n## Services and methods\n\n" +
		"In the tables, the gRPC path is the path of a Connect `POST` too. *Streams* says which side sends many messages\n" +
		"(`server`: the answer is a stream). *Role and scope* is the contract's own line: the role a key needs on a tenant or\n" +
		"on the installation, in the words of the method's comment.\n")
	methods, services := 0, 0
	for _, fd := range files {
		text, err := os.ReadFile(filepath.Join(root, "api", "proto", filepath.FromSlash(fd.Path())))
		if err != nil {
			return "", err
		}
		comments := parseProtoComments(string(text))
		for i := 0; i < fd.Services().Len(); i++ {
			sd := fd.Services().Get(i)
			name := string(sd.Name())
			purpose := shorten(firstSentence(comments.service[name]))
			if purpose == "" {
				return "", fmt.Errorf("%s has no comment in %s", sd.FullName(), fd.Path())
			}
			services++
			fmt.Fprintf(&b, "\n### %s\n\n%s\n\n", name, cell(purpose))
			b.WriteString("| Method | gRPC path (Connect: `POST` the same) | Streams | Role and scope | What it does |\n|---|---|---|---|---|\n")
			for j := 0; j < sd.Methods().Len(); j++ {
				md := sd.Methods().Get(j)
				c, ok := comments.method[name+"/"+string(md.Name())]
				if !ok {
					return "", fmt.Errorf("%s has no comment in %s", md.FullName(), fd.Path())
				}
				role, ok := roleOf(c)
				if !ok {
					return "", fmt.Errorf("%s has no Role line in %s", md.FullName(), fd.Path())
				}
				what := shorten(firstSentence(c))
				if pending[string(sd.FullName())] || pending[name+"/"+string(md.Name())] || pending[string(sd.FullName())+"/"+string(md.Name())] {
					what += " (Not served yet: answers UNIMPLEMENTED.)"
				}
				fmt.Fprintf(&b, "| `%s` | `/%s/%s` | %s | %s | %s |\n", md.Name(), sd.FullName(), md.Name(), streaming(md), cell(role), cell(what))
				methods++
			}
		}
	}
	fmt.Fprintf(&b, "\nThe contract has %d services and %d methods.\n", services, methods)
	return b.String(), nil
}
