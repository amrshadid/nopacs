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
				"A webhook delivers each event of the tenant (what nopacs watch follows) to a URL a platform serves: one HTTP POST at a time, in order, signed with a secret the platform keeps, so the platform knows a study arrived or a job ended without asking.",
				"A delivery that fails is tried again for about three days, then the webhook is paused and nothing is dropped. STATE says active, paused, expired or disabled, with the reason; FAILURES counts the failures in a row; NEXT ATTEMPT is when the next try is due; LAST is what the platform last answered. The list follows the tenant's events, so it changes as deliveries happen.",
				"Where a webhook may deliver is the installation's to decide (webhook.destinations, webhook.allow-plain-http). Every change is an admin's on the tenant, never a masked key's.",
			},
			keys: []keyHelp{
				{"enter", "the webhook whole: what it delivers, where its delivery stands, its secret versions (never a secret); changes nothing"},
				{"a", "a form: name, URL and event types; the signing secret is shown once, after"},
				{"t", "delivers one test body now and says what the platform answered; records nothing on the webhook"},
				{"p", "pauses an active webhook at once (it keeps its place), or asks where a stopped one resumes from: its place or now"},
				{"R", "asks how long the old secret keeps signing, then shows the new secret once"},
				{"s", "asks you to type the name, then skips the one event the platform refuses whatever it is sent"},
				{"d", "asks you to type the name, then deletes the webhook and its secrets"},
			},
			cmds: []keyHelp{
				cmd("nopacs webhook list <tenant>", "the webhooks and where their delivery stands"),
				cmd("nopacs webhook create <tenant> <name> <url> --type TYPE", "make one; prints its secret once"),
				cmd("nopacs webhook test <tenant> <name>", "deliver one test body"),
				cmd("nopacs webhook pause|resume <tenant> <name>", "stop deliveries, or start them again (--from-now skips the backlog)"),
				cmd("nopacs webhook rotate <tenant> <name> --overlap 24h", "a new secret, the old one signing beside it for the overlap"),
				cmd("nopacs webhook skip <tenant> <name> --yes", "move past one refused event, at the place the webhook is"),
			},
			more: "docs/use/webhooks.md",
		},
	}
}
