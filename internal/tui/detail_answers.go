// SPDX-License-Identifier: Apache-2.0

package tui

import (
	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// This file groups the screens that show the server's answer to a question
// (a preview before a change, a trial, an explanation, a dry run, a
// verification) into panels. Each answer's rows are already in the order a
// person reads them; the cuts say where one group ends and the next begins,
// and the long lists (targets, instances, rules, studies) take the whole
// width so their rows are not cut.

var (
	// batchPreviewPanels: the totals, then every target with what keeps it.
	batchPreviewPanels = splitBy("What it deletes", batchPreviewLines,
		cut{at: "Confirm token", after: true, title: "Targets", wide: true})
	// movePreviewPanels: what moves where, its size, what stands in its way,
	// what follows it.
	movePreviewPanels = splitBy("Move", movePreviewLines,
		cut{at: "Series", title: "Size"}, cut{at: "Storages", title: "Checks"}, cut{at: "Rewrite identity", title: "Then"})
	// editPreviewPanels: the edit, then every instance and its attributes.
	editPreviewPanels = splitBy("Edit", editPreviewLines,
		cut{at: "Confirm token", after: true, title: "Instances", wide: true})
	// deletePreviewPanels: what a delete removes, what each storage does,
	// what is out of reach, and the confirmation.
	deletePreviewPanels = splitBy("Delete", previewLines,
		cut{at: "On ", title: "Per storage"}, cut{at: "Sent to ", title: "Out of reach"},
		cut{at: "Retention", title: "Confirm"}, cut{at: "Confirm token", title: "Confirm"})
	// recallPreviewPanels: what a recall reads, its objects, its confirmation.
	recallPreviewPanels = splitBy("Recall", recallLines,
		cut{at: "Objects", title: "Objects"}, cut{at: "Confirm token", title: "Confirm"})
	// transferPreviewPanels: what a transfer copies, its size, its receiver,
	// what it leaves behind.
	transferPreviewPanels = splitBy("Transfer", transferPreviewLines,
		cut{at: "Studies", title: "Size"}, cut{at: "Through the receiver", title: "Receiver"}, cut{at: "Topics", title: "Left behind"})
	// disposePreviewPanels: a disposal's counts, then every study listed.
	disposePreviewPanels = splitBy("Disposal", disposePairs,
		cut{at: "Studies listed", title: "Studies listed", wide: true})
	// sealPanels: whether the log is intact, its last checkpoint, problems.
	sealPanels = splitBy("Seal", sealLines,
		cut{at: "Last checkpoint", title: "Last checkpoint", wide: true}, cut{at: "Problem", title: "Problems", wide: true})
	// switchPanels: whether a switch is ready, then what it does.
	switchPanels = splitBy("Ready", switchPairs, cut{at: "Series not in step", title: "What it does"})
	// ruleSetPanels: a version, its discard rules, its archive rules, its
	// forward rules.
	ruleSetPanels = splitBy("Version", ruleSetLines,
		cut{at: "Discard rule", title: "Discard rules", wide: true}, cut{at: "Archive rule", title: "Archive rules", wide: true},
		cut{at: "No archive rule", title: "Archive rules", wide: true}, cut{at: "Forward rule", title: "Forward rules", wide: true})
	// explainPanels: the decision, then each rule's result.
	explainPanels = splitBy("Decision", explainLines, cut{at: "Forward rules", after: true, title: "Rules", wide: true})
	// dryRunPanels: the totals, then each study.
	dryRunPanels = splitBy("Result", dryRunLines, cut{at: "Result", after: true, title: "Studies", wide: true})
	// trialPanels: the profile, each file, the summary.
	trialPanels = splitBy("Profile", trialLines,
		cut{at: "File ", title: "Files", wide: true}, cut{at: "Summary", title: "Summary", wide: true})
	// profileExplainPanels: every element and the rule that decides it.
	profileExplainPanels = splitBy("Elements", profileExplainLines)
	// profileDiffPanels: the two versions, the rules changed, the effects.
	profileDiffPanels = splitBy("Versions", profileDiffLines,
		cut{at: "Text list", title: "Text lists"}, cut{at: "Rule ", title: "Rules", wide: true}, cut{at: "Effect ", title: "Effects", wide: true})
	// headerPanels: the instance, then its header one attribute a row.
	headerPanels = splitBy("Instance", func(_ *ctx, ref any) []pair {
		in, _ := ref.(*v1.InstanceMetadata)
		return headerPairs(in)
	}, cut{at: "(", title: "Header", wide: true})
)
