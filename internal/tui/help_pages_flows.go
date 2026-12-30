// SPDX-License-Identifier: Apache-2.0

package tui

// topicWebhooks is the help page of a tenant's webhooks.
const topicWebhooks topic = "webhooks"

// pagesFlows are the pages of the screens that send the archive's events and
// data out to platforms: webhooks.
func pagesFlows() map[topic]helpPage {
	return map[topic]helpPage{
		topicWebhooks: {
			name: "webhooks",
			what: []string{
				"A webhook delivers each event of the tenant (what nopacs tenant watch follows) to a URL a platform serves: one HTTP POST at a time, in order, signed with a secret the platform keeps, so the platform knows a study arrived or a job ended without asking.",
				"A delivery that fails is tried again for about three days, then the webhook is paused and nothing is dropped. STATE says active, paused, expired or disabled, with the reason; FAILURES counts the failures in a row; NEXT ATTEMPT is when the next try is due; LAST is what the platform last answered. The list follows the tenant's events, so it changes as deliveries happen.",
				"Where a webhook may deliver is the installation's to decide (webhook.destinations, webhook.allow-plain-http). Every change is an admin's on the tenant, never a masked key's.",
				"The body is the event as JSON, or an HL7 FHIR ImagingStudy of each completed study, posted, or put on a FHIR server whose base the URL is. A FHIR server's bearer token is set on the command line only (webhook update --credential-file), never typed into a screen. Allow identified lets a FHIR body carry what was archived as received; only an admin on the installation whose key is not masked sets it.",
				"Home, Webhooks, shows the installation's own webhooks (@installation on the command line): they deliver the installation's feed (keys, grants, tenants, configuration) as event JSON, and are an admin on the installation's alone.",
			},
			keys: []keyHelp{
				{"enter", "the webhook whole: what it delivers, where its delivery stands, its secret versions (never a secret); changes nothing"},
				{"l", "its recent delivery attempts, newest first: the platform's answer or why none came, and how long each took; changes nothing"},
				{"a", "a form: name, URL, event types (opened on their own screen, in groups and presets, at most 16 or every type, each with a line of what it reports), body and, for who may set it, allow identified; enter makes one test delivery to the URL and shows its status and time; only then can you add the webhook; its signing secret is shown once, after, and leaving it opens the webhook"},
				{"e", "the form that adds one, filled in: the URL, event types, body or allow identified; the test delivery comes first, then Save the change; only what you change is sent, and the webhook keeps its place"},
				{"t", "delivers one test body now and says what the platform answered; records nothing on the webhook"},
				{"p", "pauses an active webhook at once (it keeps its place), or asks where a stopped one resumes from: its place or now"},
				{"R", "asks how long the old secret keeps signing, then shows the new secret once"},
				{"s", "asks you to type the name, then skips the one event the platform refuses whatever it is sent"},
				{"d", "asks you to type the name, then deletes the webhook and its secrets"},
			},
			cmds: []keyHelp{
				cmd("nopacs webhook list <tenant>", "the webhooks and where their delivery stands"),
				cmd("nopacs webhook create <tenant> <name> <url> --type TYPE", "make one; prints its secret once"),
				cmd("nopacs webhook update <tenant> <name> --format fhir-imagingstudy --fhir-server --credential-file F", "a FHIR server body with its bearer token"),
				cmd("nopacs webhook list @installation", "the installation's own webhooks"),
				cmd("nopacs webhook test <tenant> <name>", "deliver one test body"),
				cmd("nopacs webhook deliveries <tenant> <name>", "the recent delivery attempts, newest first"),
				cmd("nopacs webhook pause|resume <tenant> <name>", "stop deliveries, or start them again (--from-now skips the backlog)"),
				cmd("nopacs webhook rotate <tenant> <name> --overlap 24h", "a new secret, the old one signing beside it for the overlap"),
				cmd("nopacs webhook skip <tenant> <name> --yes", "move past one refused event, at the place the webhook is"),
			},
			more: "docs/use/webhooks.md",
		},
	}
}
