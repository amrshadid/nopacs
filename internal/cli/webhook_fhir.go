// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// The prefixes of the webhook's format and mode enums.
const (
	webhookFormatPrefix = "WEBHOOK_FORMAT_"
	webhookModePrefix   = "WEBHOOK_MODE_"
)

// webhookBodyFlags are a webhook's format, mode and FHIR server
// credential, on create and update.
type webhookBodyFlags struct {
	format       string
	fhirServer   bool
	credEnv      string
	credFile     string
	credStdin    bool
	noCredential bool
	identified   bool
}

// add registers the flags on a command; forUpdate adds --no-credential.
func (f *webhookBodyFlags) add(cmd *cobra.Command, forUpdate bool) {
	fl := cmd.Flags()
	fl.StringVar(&f.format, "format", "", "what each delivery's body holds: event-json (the default: the event in the Standard Webhooks envelope) "+
		"or fhir-imagingstudy (an HL7 FHIR 4.0.1 ImagingStudy of the study a completion event names)")
	enumCompletion(cmd, "format", v1.WebhookFormat_name, webhookFormatPrefix)
	fl.BoolVar(&f.fhirServer, "fhir-server", false, "the URL is a FHIR server's base: each study is put there by a conditional update "+
		"on its Study Instance UID, rather than posted as a notification (needs --format fhir-imagingstudy)")
	fl.StringVar(&f.credEnv, "credential-env", "", "fhir-server: name of the environment variable that holds the server's bearer token")
	fl.StringVar(&f.credFile, "credential-file", "", "fhir-server: path of a file, readable only by you, that holds the bearer token")
	fl.BoolVar(&f.credStdin, "credential-stdin", false, "fhir-server: read the bearer token from standard input, up to its end")
	cmd.MarkFlagsMutuallyExclusive("credential-env", "credential-file", "credential-stdin")
	fl.BoolVar(&f.identified, "allow-identified", false, "let a FHIR body carry the values of studies archived as received (their UIDs, "+
		"date and descriptions, the sender's own); needs admin on the installation, never a masked key (--allow-identified=false clears it)")
	if forUpdate {
		fl.BoolVar(&f.noCredential, "no-credential", false, "remove the bearer token held")
		cmd.MarkFlagsMutuallyExclusive("no-credential", "credential-env")
		cmd.MarkFlagsMutuallyExclusive("no-credential", "credential-file")
		cmd.MarkFlagsMutuallyExclusive("no-credential", "credential-stdin")
	}
}

// apply sets on w what the flags given say, and returns the mask path of
// each field they set; the credential is read from its source, never from
// an argument (readStowCredential's rules).
func (a *app) applyWebhookBody(cmd *cobra.Command, f *webhookBodyFlags, w *v1.Webhook) ([]string, error) {
	var paths []string
	fl := cmd.Flags()
	if fl.Changed("format") {
		v, err := parseEnum[v1.WebhookFormat]("format", f.format, v1.WebhookFormat_name, webhookFormatPrefix)
		if err != nil {
			return nil, err
		}
		w.Format = v
		paths = append(paths, "format")
	}
	if fl.Changed("fhir-server") {
		w.Mode = v1.WebhookMode_WEBHOOK_MODE_NOTIFY
		if f.fhirServer {
			w.Mode = v1.WebhookMode_WEBHOOK_MODE_FHIR_SERVER
		}
		paths = append(paths, "mode")
	}
	if fl.Changed("allow-identified") {
		w.AllowIdentified = f.identified
		paths = append(paths, "allow_identified")
	}
	cred, err := a.readStowCredential(&senderFlags{credEnv: f.credEnv, credFile: f.credFile, credStdin: f.credStdin})
	if err != nil {
		return nil, err
	}
	switch {
	case cred != "":
		w.Credential = cred
		paths = append(paths, "credential")
	case f.noCredential:
		paths = append(paths, "credential")
	}
	return paths, nil
}

// webhookBodyText is a webhook's format and mode as one line.
func webhookBodyText(w *v1.Webhook) string {
	format := webhookWord(w.GetFormat(), webhookFormatPrefix)
	if w.GetFormat() == v1.WebhookFormat_WEBHOOK_FORMAT_UNSPECIFIED {
		format = "event-json"
	}
	switch {
	case w.GetMode() == v1.WebhookMode_WEBHOOK_MODE_FHIR_SERVER && w.GetCredentialSet():
		format += ", put on a FHIR server, with a bearer token"
	case w.GetMode() == v1.WebhookMode_WEBHOOK_MODE_FHIR_SERVER:
		format += ", put on a FHIR server"
	default:
		format += ", posted as a signed notification"
	}
	if w.GetAllowIdentified() {
		format += "; allow-identified: values archived as received leave"
	}
	return format
}

// errNoWebhookChange is an update that names nothing to change.
var errNoWebhookChange = fault.New(fault.Invalid, "nothing to change: give --url, --type, --all-types, --format, --fhir-server, "+
	"a credential flag, --no-credential or --allow-identified")
