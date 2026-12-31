// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"

	"github.com/spf13/cobra"
)

// relation says, for one noun, what it needs before it works, what uses it,
// and one command that makes one. The page of a noun shows the first two as
// lines under its definition and the third as its example, so a person reads
// the things a noun depends on and the things that depend on it where they
// already look, never by trying.
type relation struct {
	needs, usedBy, example string
}

// relations is the table of every noun's relations. Each line says only what
// the server enforces; TestRelationsNameRealCommands checks that every
// command a line names exists.
var relations = map[string]relation{
	"tenant": {
		needs:  "the server running; an admin key unless you are the server's local operator; for a Postgres tenant, a database that already exists",
		usedBy: "everything else: storages, profiles, receivers, senders and nodes belong to one tenant, and every command of them takes it first",
		example: `  nopacs tenant create lab1
  nopacs tenant status lab1`,
	},
	"storage": {
		needs:   "a directory root (setting storage.directory-roots) or an S3 endpoint (setting storage.s3-endpoints), which the installation's admin allows",
		usedBy:  "receivers (where what arrives is archived), replicas, retention rules that match a primary storage",
		example: `  nopacs storage create lab1 main --type dir --root fast --path main`,
	},
	"profile": {
		needs:  "a base the server ships (nopacs profile bases) or a JSON document of your own",
		usedBy: "receivers (a receiver runs one version, --profile NAME@VERSION), route rules, deid check and dry-run",
		example: `  nopacs profile create lab1 research --base annex-e/basic:2026d
  nopacs profile try lab1 --profile research@1 FILE`,
	},
	"receiver": {
		needs:   "a storage (nopacs storage create); a profile version unless the tenant allows archiving as received (nopacs profile create); for DIMSE, a port the installation allotted (setting receiver.ports)",
		usedBy:  "receptions (what arrived), routing rules (nopacs route), retention rules that match a receiver; it may forward to senders",
		example: `  nopacs receiver create lab1 scanner1 --storage main --profile research@1 --aet NOPACS --allow-aet-from SCANNER@10.0.0.0/24 --enabled`,
	},
	"route": {
		needs:   "a receiver (nopacs receiver create); the storages and senders its rules name",
		usedBy:  "the receiver, which runs the active rule set on each new study",
		example: `  nopacs route create lab1 scanner1 rules.json --activate --comment "MR to the research storage"`,
	},
	"sender": {
		needs:   "a destination the installation allows (setting sender.destinations); for DIMSE, an AE title of your own to call with",
		usedBy:  "send jobs (nopacs job create), receivers that list it in forward-to, route rules that forward",
		example: `  nopacs sender create lab1 pacs --type dimse --host archive2.lab.example --port 104 --called-aet PACS --calling-aet NOPACS --enabled`,
	},
	"node": {
		needs:   "a destination the installation allows (setting sender.destinations); a receiver of the tenant that takes what the node sends",
		usedBy:  "node query and node retrieve, and the retrieve jobs that job report describes",
		example: `  nopacs node create lab1 pacs --host pacs.lab.example --port 104 --called-aet PACS --calling-aet NOPACS --receiver scanner`,
	},
	"job": {
		needs:  "a sender for a send job; an import receiver for an import job; a profile version for a deid job; archived data to act on",
		usedBy: "job watch and job report follow it; a receiver that forwards makes send jobs by itself",
		example: `  nopacs job create lab1 --sender pacs pat-0017
  nopacs job watch lab1 JOB_ID`,
	},
	"reception": {
		needs:   "a receiver that has received data; the server makes receptions, no command does",
		usedBy:  "the catalog (what a reception archived), forwarding (a finished reception is sent on), quarantine (what it could not archive)",
		example: `  nopacs reception list lab1`,
	},
	"quarantine": {
		needs:   "a file a receiver could not archive as it is; it waits here for a person",
		usedBy:  "tenant status counts it; release runs the file through the pipeline again, reject removes its bytes",
		example: `  nopacs quarantine list lab1`,
	},
	"catalog": {
		needs:  "archived data: a receiver that has received and archived files",
		usedBy: "patient show, study show and series show take what it lists; dataset download and search read it too",
		example: `  nopacs catalog patients lab1
  nopacs catalog series lab1`,
	},
	"patient": {
		needs:   "archived data (nopacs catalog patients lists the labels)",
		usedBy:  "holds, corrections, transfers and downloads name a patient by its label",
		example: `  nopacs patient show lab1 pat-0017`,
	},
	"study": {
		needs:   "archived data (nopacs catalog studies lists the labels)",
		usedBy:  "holds, corrections, transfers, send jobs and downloads name a study as <patient>/<study>",
		example: `  nopacs study show lab1 pat-0017/stu-2026-03-02`,
	},
	"series": {
		needs:   "archived data (nopacs catalog series lists the labels)",
		usedBy:  "holds, corrections, send jobs and downloads name a series as <patient>/<study>/<series>",
		example: `  nopacs series show lab1 pat-0017/stu-2026-03-02/ser-0004`,
	},
	"search": {
		needs:   "archived data, and the reader role on the tenant",
		usedBy:  "nothing depends on it; it finds the labels that patient show, study show, series show, holds and downloads take",
		example: `  nopacs search lab1 'Modality == "MR"' --level study`,
	},
	"topic": {
		needs:   "a patient, study or series to name (nopacs catalog patients lists the labels), and the writer role on the tenant to change a topic",
		usedBy:  "nothing depends on it: a topic grants nothing and no rule reads it; a search finds the rows that carry one, and topics_changed events tell a platform",
		example: `  nopacs topic add lab1 pat-0017/stu-01 to-check`,
	},
	"dataset": {
		needs:   "the reader role on the tenant and the things to take: a patient, study or series, or a file of references",
		usedBy:  "nothing; it is how data leaves for a person's own disk, checked as it arrives",
		example: `  nopacs dataset download lab1 pat-0017 --out ./dl`,
	},
	"transfer": {
		needs:   "admin on the source tenant and writer on the target; a receiver of type job in the target tenant",
		usedBy:  "nothing; the target's own routing and profile apply to what arrives",
		example: `  nopacs transfer create lab1 pat-0017/stu-1 --to lab2 --reason "study belongs to the trial in lab2" --preview`,
	},
	"correction": {
		needs:   "archived data to change, and a reason in words",
		usedBy:  "a hold stops a delete; undo brings a delete back during its grace period; purge removes the bytes for good",
		example: `  nopacs correction relabel lab1 pat-3f9a --label pat-0042 --reason "wrong patient id at the scanner"`,
	},
	"rejection": {
		needs:   "a DIMSE or stow receiver whose rejection policy lists the caller and the note's title",
		usedBy:  "the corrections it makes, one per series it hides; correction undo or rejection undo shows the data again during the grace period",
		example: `  nopacs receiver update lab1 scanner --rejection-caller CT1@10.0.0.0/24 --rejection-title quality`,
	},
	"hold": {
		needs:   "a patient, study or series (or the whole tenant) to cover, and a reason",
		usedBy:  "delete, purge and retention disposal all refuse what an active hold covers",
		example: `  nopacs hold place lab1 pat-0017 --reason "litigation hold 2026-114"`,
	},
	"retention": {
		needs:  "studies in the catalog; a rule matches the whole tenant or one receiver, route or primary storage",
		usedBy: "the daily pass that lists due studies for review or deletes them as corrections; a hold stops it",
		example: `  nopacs retention rule list lab1
  nopacs retention due lab1`,
	},
	"replica": {
		needs:   "a second storage of the tenant that holds nothing yet (nopacs storage create --replica-of PRIMARY)",
		usedBy:  "reads that find a primary's object damaged; repair and switch; purges, which wait for replicas",
		example: `  nopacs replica list lab1`,
	},
	"deid": {
		needs:   "a profile version (nopacs profile create) and archived data to judge",
		usedBy:  "job watch and job show follow what it makes; deid rerun can write new revisions",
		example: `  nopacs deid check lab1 --wait`,
	},
	"key": {
		needs:   "the admin role on the installation (to make a key or decide a key request); a key may rotate itself; asking for a key with key request needs none",
		usedBy:  "grants give it roles; a stow receiver lists the keys it takes",
		example: `  nopacs key create --holder "nightly export" --role reader --tenant lab1`,
	},
	"grant": {
		needs:   "a key (nopacs key create) and a tenant or the installation",
		usedBy:  "every command: a key with no grant can do nothing",
		example: `  nopacs grant set KEY_ID --role reader --tenant lab1`,
	},
	"webhook": {
		needs:   "a URL the installation allows (setting webhook.destinations); a platform that verifies the signature",
		usedBy:  "the tenant's event feed, which it delivers; nothing else depends on it",
		example: `  nopacs webhook create lab1 platform https://platform.lab.example/nopacs --type study-settled`,
	},
	"worklist": {
		needs:   "a DIMSE receiver whose worklist is turned on (receiver update --wl-find)",
		usedBy:  "modalities, which ask the receiver for their scheduled steps; MPPS ends a step",
		example: `  nopacs worklist list lab1`,
	},
	"prepared": {
		needs:   "a receiver of the tenant with --accept-given-labels (nopacs receiver update), and the writer role on the tenant",
		usedBy:  "receptions, which archive the files of a prepared study under its labels and ids; study_prepared and study_filled events tell a platform",
		example: `  nopacs prepared study create lab1 S-001/S-001-MR1`,
	},
	"setting": {
		needs:  "the reader role on the scope (installation or tenant) to read a setting, the admin role to change one",
		usedBy: "everything the installation's admin allows: storage roots, receiver ports, sender destinations",
		example: `  nopacs setting list
  nopacs setting list --definitions`,
	},
	"audit": {
		needs:   "the admin role on the scope (installation or tenant)",
		usedBy:  "nothing depends on it; every request writes to it",
		example: `  nopacs audit list`,
	},
	"backup": {
		needs:   "the admin role on the installation; a place on the server for the backup, or a bucket",
		usedBy:  "nopacs-server backup verify and restore, run on the server's machine",
		example: `  nopacs backup create --out /backups/nopacs-2026-11-24.backup`,
	},
	"mcp": {
		needs:   "a masked key (nopacs key create --masked) with a grant on the tenants the assistant may read, saved in a context or a key file",
		usedBy:  "an AI assistant's host, which starts nopacs mcp (nopacs mcp config prints how) or reaches its HTTPS gateway",
		example: `  nopacs mcp config --format servers-json --context lab-agent`,
	},
	"context": {
		needs:   "a server's address and, for the network, a key file",
		usedBy:  "every command: --context NAME, NOPACS_CONTEXT or the current context finds the server",
		example: `  nopacs context list`,
	},
}

// applyRelations puts each noun's Needs and Used by lines under the first
// paragraph of its help and its example in its examples, so every noun page
// answers what it depends on, what depends on it, and how to make one.
func applyRelations(root *cobra.Command) {
	for _, c := range root.Commands() {
		r, ok := relations[c.Name()]
		if !ok {
			continue
		}
		c.Long = insertAfterFirstParagraph(c.Long, hanging("Needs:", r.needs)+"\n"+hanging("Used by:", r.usedBy))
		if c.Example == "" {
			c.Example = r.example
		}
	}
}

// insertAfterFirstParagraph returns text with block set after its first
// sentence paragraph, between blank lines: the first paragraph that ends a
// sentence, so a paragraph that leads into an indented list (it ends with a
// colon) is not cut from its list.
func insertAfterFirstParagraph(text, block string) string {
	paras := strings.Split(text, "\n\n")
	for i, p := range paras {
		if t := strings.TrimSpace(p); strings.HasSuffix(t, ".") && !strings.HasPrefix(p, " ") {
			head := strings.Join(paras[:i+1], "\n\n")
			if i+1 == len(paras) {
				return head + "\n\n" + block
			}
			return head + "\n\n" + block + "\n\n" + strings.Join(paras[i+1:], "\n\n")
		}
	}
	return text + "\n\n" + block
}

// hanging writes label and text as one item whose continuation lines are
// indented under the text, 78 columns wide.
func hanging(label, text string) string {
	const indent = 10
	pad := strings.Repeat(" ", indent)
	var b strings.Builder
	line := label + strings.Repeat(" ", indent-len(label))
	for _, w := range strings.Fields(text) {
		if len(line)+1+len(w) > 78 && strings.TrimSpace(line) != "" && len(line) > indent {
			b.WriteString(strings.TrimRight(line, " ") + "\n")
			line = pad
		}
		if len(line) > indent {
			line += " "
		}
		line += w
	}
	b.WriteString(line)
	return b.String()
}
