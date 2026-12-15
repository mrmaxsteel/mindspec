package kernel

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/mrmaxsteel/mindspec/internal/contextpack"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate/idrender"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/rules"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

const briefRecovery = "mindspec next-action"

// Brief renders an actor's durable inputs without running a reducer or writing files.
func Brief(s State, step string) (body string, err error) {
	phase.ObserveOperation("brief")
	defer func() {
		if err != nil {
			err = pathFailure(err, "cannot render brief: ", briefRecovery)
		}
	}()
	r, exists := s.Records[step]
	t, has, e := r.Tuple()
	if !s.Enrolled || !exists || !owned(s, step) || e != nil || !has {
		return "", termsafe.NewFailure("brief requires an actor step of an enrolled spec", "mindspec next-action; select an actor step and rerun brief")
	}
	switch t.Kind {
	case "implement", "review-slot", "lens", "verify", "fix", "change-judge":
	default:
		return "", termsafe.NewFailure("brief requires an actor step of an enrolled spec", "mindspec next-action; select an actor step and rerun brief")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## %s\n\nStep: %s\n", t.Kind, termsafe.Escape(step))
	sub, _, err := Decode[Subject](r.Metadata, KeySubject)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&b, "Subject: %s\n", termsafe.Escape(sub.Commit))
	switch t.Kind {
	case "implement":
		fmt.Fprintf(&b, "Read the work-item brief:\nmindspec next %s --emit-only\n", briefQuote(t.WorkItem))
		if err := renderVerification(&b, s, t.WorkItem); err != nil {
			return "", err
		}
		if err := renderBriefRules(&b, "implementer"); err != nil {
			return "", err
		}
	case "review-slot":
		reg, _, err := Decode[RegistrationRecord](s.Records[activeGate(s, t.Gate)].Metadata, KeyRegistration)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "Read the slot brief:\nmindspec panel prompt %s --slot R%d --spec %s\n", briefQuote(reg.Slug), t.Slot, briefQuote(idrender.Spec(s.SpecID)))
	case "verify":
		b.WriteString(verifyRecordFields)
		findings, has, err := Decode[[]Finding](r.Metadata, KeyFindings)
		if err != nil {
			return "", err
		}
		if !has || len(findings) == 0 {
			return "", fmt.Errorf("verify step has no mindspec_findings")
		}
		renderFindings(&b, findings)
	case "fix":
		if err := renderBriefContext(&b, s, t.WorkItem); err != nil {
			return "", err
		}
		findings, has, err := Decode[[]Finding](r.Metadata, KeyReproduced)
		if err != nil {
			return "", err
		}
		if !has || len(findings) == 0 {
			return "", fmt.Errorf("fix step has no mindspec_reproduced")
		}
		b.WriteString("\nFix these reproduced findings.\n")
		renderFindings(&b, findings)
		if err := renderVerification(&b, s, t.WorkItem); err != nil {
			return "", err
		}
		if err := renderBriefRules(&b, "fixer"); err != nil {
			return "", err
		}
	case "lens":
		b.WriteString("The record must have no absolute home or temporary paths in any string field.\n")
		if err := renderBriefContext(&b, s, t.WorkItem); err != nil {
			return "", err
		}
		gate := activeGate(s, t.Gate)
		round, _, err := Decode[GateRound](s.Records[gate].Metadata, KeyRound)
		if err != nil {
			return "", err
		}
		paths, err := briefScope(s, gate, round)
		if err != nil {
			return "", err
		}
		renderPaths(&b, "Files in Scope", paths)
		base, err := briefBase(s, t.WorkItem, round.Subject)
		if err != nil {
			return "", err
		}
		if err := renderBriefDiff(&b, s, base, sub.Commit, paths); err != nil {
			return "", err
		}
		b.WriteString("\nReturn a record with step and lenses; each lens has slot and lens. Give one nonempty lens to each non-adversarial slot and none to an adversarial slot.\n")
	case "change-judge":
		gate := activeGate(s, t.Gate)
		accepted, err := AcceptedSubject(s, gate)
		if err != nil {
			return "", err
		}
		source := judgementGate(s, s.Records[gate])
		round, _, err := Decode[GateRound](source.Metadata, KeyRound)
		if err != nil {
			return "", err
		}
		ceiling := round.SlotCount
		if ceiling == 0 {
			reg, _, err := Decode[RegistrationRecord](source.Metadata, KeyRegistration)
			if err != nil {
				return "", err
			}
			ceiling = len(reg.Slots)
		}
		fmt.Fprintf(&b, "Accepted subject: %s\nNew subject: %s\nSlot ceiling: %d\n", termsafe.Escape(accepted), termsafe.Escape(sub.Commit), ceiling)
		paths, err := subjectPaths(s, gate, accepted, sub.Commit)
		if err != nil {
			return "", err
		}
		renderPaths(&b, "Changed paths", paths)
		if err := renderBriefDiff(&b, s, accepted, sub.Commit, paths); err != nil {
			return "", err
		}
		b.WriteString("\nReturn carry-over with a reason, or re-panel with slot_count and paths covering every changed path. Include value, old_subject, and new_subject.\n")
	}
	if recordKind(t.Kind) {
		lease, _, err := CurrentLease(s, r)
		if err != nil {
			return "", err
		}
		dir, err := kernelTempDir(s.Root, false)
		if err != nil {
			return "", err
		}
		name := filepath.Join(dir, "records", fmt.Sprintf("%s.g%d.json", step, lease.Generation))
		fmt.Fprintf(&b, "\nRecord path: %s\nCreate its parent directory if needed. Write the record there; do not commit it.\n", termsafe.Escape(name))
		renderSubmissionRoute(&b, s, r, "--record", briefQuote(name))
	}
	if t.Kind == "implement" || t.Kind == "fix" {
		renderSubmissionRoute(&b, s, r, "--commit", "<commit>")
	}
	return b.String(), nil
}

// renderSubmissionRoute names only the route selected by the lease.
func renderSubmissionRoute(b *strings.Builder, s State, r Record, flag, evidence string) {
	lease, _, _ := CurrentLease(s, r)
	if lease.ToolBinding != "" {
		fmt.Fprintf(b, "\nCall the %s tool with the result JSON in payload. Fix validation errors and retry in this session.\n", panel.SubmitTool)
		return
	}
	fmt.Fprintf(b, "\nSubmit with the submission token on stdin:\nmindspec submit %s --token - %s %s\nOr call the %s tool with token, target and payload.\n", briefQuote(r.Key()), flag, evidence, panel.SubmitTool)
}

// ReviewSlotBody renders the shared round body. Prior asks come only from metadata.
func ReviewSlotBody(s State, gate string) (body string, err error) {
	phase.ObserveOperation("brief")
	defer func() {
		if err != nil {
			err = pathFailure(err, "cannot render review brief: ", briefRecovery)
		}
	}()
	g := s.Records[gate]
	t, has, err := g.Tuple()
	if err != nil {
		return "", err
	}
	if !s.Enrolled || !owned(s, gate) || !has || (t.Kind != "bead-gate" && t.Kind != "final-gate") {
		return "", fmt.Errorf("review brief requires an enrolled gate")
	}
	round, has, err := Decode[GateRound](g.Metadata, KeyRound)
	if err != nil {
		return "", err
	}
	if !has {
		return "", fmt.Errorf("gate has no authorized round")
	}
	var b strings.Builder
	b.WriteString("## Summary\n\n")
	if err := renderBriefContext(&b, s, t.WorkItem); err != nil {
		return "", err
	}
	paths, err := briefScope(s, gate, round)
	if err != nil {
		return "", err
	}
	renderPaths(&b, "Files in Scope", paths)
	if t.Kind == "final-gate" {
		base, err := briefBase(s, "", round.Subject)
		if err != nil {
			return "", err
		}
		if err := renderBriefDiff(&b, s, base, round.Subject, paths); err != nil {
			return "", err
		}
	}
	if round.Round > 1 && round.Prior != nil {
		paths, err := subjectPaths(s, gate, round.Prior.Subject, round.Subject)
		if err != nil {
			return "", err
		}
		renderPaths(&b, "Paths changed since the prior round subject", paths)
	}
	b.WriteString("\n## Prior-Round Asks\n\n")
	if round.Prior == nil || len(round.Prior.Asks) == 0 {
		b.WriteString("None.\n")
	} else {
		for _, ask := range round.Prior.Asks {
			renderFindings(&b, []Finding{ask.Finding})
			for _, ret := range ask.Returns {
				fmt.Fprintf(&b, "Return: %s\n", termsafe.Escape(ret.Return))
				for _, field := range []struct{ name, value string }{{"Ground", ret.Ground}, {"Acceptance criterion", ret.AC}, {"Reason", ret.Reason}, {"Evidence", ret.Evidence}, {"Target", ret.Target}} {
					if field.value != "" {
						fmt.Fprintf(&b, "%s: %s\n", field.name, termsafe.Escape(field.value))
					}
				}
			}
		}
	}
	b.WriteString("\nDo not raise a refuted or deferred finding again without new evidence.\n")
	return b.String(), nil
}

// renderBriefRules prints the conduct rules of one actor scope from the one
// section that rules.Section renders, so a fresh agent gets them from its brief.
func renderBriefRules(b *strings.Builder, scope string) error {
	section, err := rules.Section(scope)
	if err != nil {
		return err
	}
	b.WriteString(section)
	return nil
}

// verifyRecordFields names the fields of the verify record and their values.
const verifyRecordFields = `
Return a record with these fields:
- step: the Step value above
- subject: the Subject value above
- returns: one entry for each finding below
Each entry in returns has these fields:
- slot: the slot of the finding, a string
- round: the round of the finding, a number
- finding: the finding as a string, ccr[<i>] or veto, not a number
- finding_sha256: the Digest value of the finding
- return: reproduced, refuted, or deferred
A refuted entry also needs ground, reason, and evidence (the resolving evidence); an out_of_acceptance_scope ground also needs ac. A deferred entry also needs reason and target. A veto cannot be deferred.
`

func renderFindings(b *strings.Builder, findings []Finding) {
	for _, f := range findings {
		fmt.Fprintf(b, "\nFinding: %s round %d %s\nDigest: %s\nText: %s\n", termsafe.Escape(f.Slot), f.Round, termsafe.Escape(f.Finding), termsafe.Escape(f.FindingSHA256), termsafe.Escape(f.Text))
	}
}
func renderPaths(b *strings.Builder, title string, paths []string) {
	fmt.Fprintf(b, "\n## %s\n\n", title)
	if len(paths) == 0 {
		b.WriteString("None.\n")
	}
	renderBriefPathLines(b, paths, "- Path: ")
}
func renderBriefContext(b *strings.Builder, s State, item string) error {
	fmt.Fprintf(b, "Spec: %s\nPlan: %s\n", termsafe.Escape(filepath.Join(s.SpecDir, "spec.md")), termsafe.Escape(filepath.Join(s.SpecDir, "plan.md")))
	items := []string{item}
	if item == "" {
		items = s.Items
		if _, recorded := s.Records[s.Epic].Metadata["mindspec_fork_sha"]; !recorded {
			// Base selection owns refusals; a summary does not require a base.
			if ref, err := briefDefaultRef(s.Root); err == nil {
				fmt.Fprintf(b, "Base fallback: merge-base %s and the reviewed subject.\n", termsafe.Escape(ref))
			}
		}
	}
	for i, id := range items {
		r, ok := s.Records[id]
		if !ok {
			return fmt.Errorf("work-item context is absent")
		}
		fmt.Fprintf(b, "Work item: %s\nTitle: %s\n", termsafe.Escape(id), termsafe.Escape(r.Title))
		if item == "" {
			heading := r.Title
			for strings.HasPrefix(heading, "[") {
				_, rest, found := strings.Cut(heading, "] ")
				if !found {
					break
				}
				heading = rest
			}
			anchor := strings.Map(func(r rune) rune {
				if r == ' ' {
					return '-'
				}
				if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
					return unicode.ToLower(r)
				}
				return -1
			}, heading)
			if anchor == "" {
				anchor = fmt.Sprintf("bead-%d", i+1)
			}
			fmt.Fprintf(b, "Plan section: %s#%s\n", termsafe.Escape(filepath.Join(s.SpecDir, "plan.md")), termsafe.Escape(anchor))
		} else {
			renderBriefFence(b, "Context", r.Description)
			design, err := briefRequirements(s, r.Design)
			if err != nil {
				return err
			}
			if design != "" {
				renderBriefFence(b, "Design", design)
			}
		}
	}
	return nil
}

// briefRequirements checks unrecorded requirements only on the kernel brief path.
func briefRequirements(s State, design string) (string, error) {
	if !strings.Contains("\n"+design, "\nRequirements reference: ") {
		tree := workspace.TreeRootForSpecDir(s.SpecDir)
		if tree == "" {
			tree = s.Root
		}
		path, err := filepath.Rel(tree, filepath.Join(s.SpecDir, "spec.md"))
		if err != nil {
			return "", err
		}
		branch, err := workspace.SpecBranch(s.SpecID)
		if err != nil {
			return "", err
		}
		// Older designs may have no spec branch or committed spec file.
		text, err := actorGit(s.Root, "show", "refs/heads/"+branch+":"+filepath.ToSlash(path))
		if err == nil && contextpack.ExtractSection(text, "Requirements") != "" {
			return "", termsafe.NewFailure("requirements digest does not match the spec branch", "mindspec repair requirements-digest "+idrender.Spec(s.SpecID))
		}
	}
	return contextpack.ResolveRequirements(s.Root, s.SpecID, design)
}

func briefScope(s State, gate string, round GateRound) ([]string, error) {
	if len(round.Paths) > 0 {
		return round.Paths, nil
	}
	t, _, _ := s.Records[gate].Tuple()
	base, err := briefBase(s, t.WorkItem, round.Subject)
	if err != nil {
		return nil, err
	}
	return subjectPaths(s, gate, base, round.Subject)
}
func briefBase(s State, item, subject string) (string, error) {
	if item == "" {
		if value, exists := s.Records[s.Epic].Metadata["mindspec_fork_sha"]; exists {
			base, _ := value.(string)
			checked, err := strictBriefBase(s.Root, base, subject)
			if err != nil {
				return "", termsafe.NewFailure("recorded fork commit "+err.Error(), briefForkRecovery(s, subject))
			}
			return mergedBriefBase(s.Root, checked, subject), nil
		}
		ref, err := briefDefaultRef(s.Root)
		if err != nil {
			return "", termsafe.NewFailure(err.Error(), briefForkRecovery(s, subject))
		}
		if shallow, err := actorGit(s.Root, "rev-parse", "--is-shallow-repository"); err == nil && shallow == "true" {
			return "", termsafe.NewFailure("cannot select a brief base: the history is shallow", "git fetch --unshallow origin")
		}
		base, err := actorGit(s.Root, "merge-base", ref, subject)
		if err != nil {
			return "", termsafe.NewFailure(ref+" and subject "+subject+" share no history", briefForkRecovery(s, subject))
		}
		checked, err := strictBriefBase(s.Root, base, subject)
		if err != nil {
			return "", termsafe.NewFailure("brief base from "+ref+" for subject "+subject+" "+err.Error(), briefForkRecovery(s, subject))
		}
		return checked, nil
	}
	claimRecovery := "restore the passed implementation claim and its original lease for work item " + briefQuote(item) + "; no command can recover the original lease"
	for _, id := range s.Steps {
		r := s.Records[id]
		t, _, _ := r.Tuple()
		if t.Kind == "implement" && t.WorkItem == item && passed(s, r) {
			lease, has, err := CurrentLease(s, r)
			if err != nil {
				return "", termsafe.NewWrappedFailure(err, "implementation claim lease is invalid", claimRecovery)
			}
			if has && lease.ClaimBase != "" {
				return lease.ClaimBase, nil
			}
		}
	}
	return "", termsafe.NewFailure("work item has no passed implementation claim base", claimRecovery)
}

// mergedBriefBase moves the recorded fork up to the merge base of the default
// ref and the subject. A spec branch that merged the default branch after its
// fork would otherwise count the merged changes as its own. The fork stays the
// floor: the merge base is used only when the fork is its ancestor and it is a
// strict ancestor of the subject. Without a default ref, or in a shallow
// history, the fork is kept.
func mergedBriefBase(root, fork, subject string) string {
	ref, err := briefDefaultRef(root)
	if err != nil {
		return fork
	}
	if shallow, err := actorGit(root, "rev-parse", "--is-shallow-repository"); err != nil || shallow == "true" {
		return fork
	}
	base, err := actorGit(root, "merge-base", ref, subject)
	if err != nil {
		return fork
	}
	checked, err := strictBriefBase(root, base, subject)
	if err != nil || checked == fork {
		return fork
	}
	if _, err := actorGit(root, "merge-base", "--is-ancestor", fork, checked); err != nil {
		return fork
	}
	return checked
}

// strictBriefBase checks a final brief base and returns its full commit id.
func strictBriefBase(root, base, subject string) (string, error) {
	if !objectID(base) {
		return "", fmt.Errorf("is invalid")
	}
	commit, err := actorGit(root, "rev-parse", "--verify", strings.ToLower(base)+"^{commit}")
	if err != nil || !objectID(commit) {
		return "", fmt.Errorf("is absent")
	}
	target, err := actorGit(root, "rev-parse", "--verify", subject+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("cannot resolve the reviewed subject")
	}
	if commit == target {
		return "", fmt.Errorf("equals the reviewed subject")
	}
	if _, err := actorGit(root, "merge-base", "--is-ancestor", commit, target); err != nil {
		return "", fmt.Errorf("is not an ancestor of the reviewed subject")
	}
	return commit, nil
}

func briefForkRecovery(s State, subject string) string {
	ref, _ := briefDefaultRef(s.Root)
	base, err := actorGit(s.Root, "merge-base", ref, subject)
	if err == nil {
		if checked, err := strictBriefBase(s.Root, base, subject); err == nil {
			return fmt.Sprintf("bd update %s --set-metadata mindspec_fork_sha=%s", briefQuote(s.Epic), briefQuote(checked))
		}
	}
	return fmt.Sprintf("select a fork commit that is a strict ancestor of subject %s; run bd update %s --set-metadata mindspec_fork_sha='<strict-ancestor-commit>'", subject, briefQuote(s.Epic))
}

const inlineDiffLimit = 256 * 1024
const briefPathListLimit = 8 * 1024

// renderBriefPathLines bounds the rendered text, including escape expansion.
func renderBriefPathLines(b *strings.Builder, paths []string, prefix string) {
	used := 0
	for i, path := range paths {
		line := prefix + termsafe.Escape(path) + "\n"
		if used+len(line) > briefPathListLimit {
			fmt.Fprintf(b, "%d paths omitted.\n", len(paths)-i)
			return
		}
		b.WriteString(line)
		used += len(line)
	}
}

// briefDefaultRef uses a candidate only when it resolves to a commit.
func briefDefaultRef(root string) (string, error) {
	candidates := []string{}
	if ref, err := actorGit(root, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD"); err == nil && strings.HasPrefix(ref, "refs/remotes/origin/") {
		candidates = append(candidates, ref)
	}
	candidates = append(candidates, "refs/remotes/origin/main", "refs/remotes/origin/master")
	for _, ref := range candidates {
		if _, err := actorGit(root, "rev-parse", "--verify", ref+"^{commit}"); err == nil {
			return ref, nil
		}
	}
	return "", fmt.Errorf("cannot resolve brief base from %s", strings.Join(candidates, ", "))
}

func renderBriefDiff(b *strings.Builder, s State, old, newest string, paths []string) error {
	b.WriteString("\n## Diff\n\n")
	fmt.Fprintf(b, "Base: %s\n", termsafe.Escape(old))
	if len(paths) == 0 {
		b.WriteString("None.\n")
		return nil
	}
	span := old + ".." + newest
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", span, "--"}
	data, err := actorGitBytes(s.Root, append(args, paths...)...)
	if err != nil {
		return err
	}
	escaped := termsafe.Escape(string(data))
	if len(escaped) > inlineDiffLimit {
		b.WriteString("Diff exceeds the inline limit. Changed paths with added and deleted line counts:\n")
		stats, err := actorGitBytes(s.Root, append([]string{"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--numstat", span, "--"}, paths...)...)
		if err != nil {
			return err
		}
		b.WriteString("Line counts:\n")
		renderBriefPathLines(b, strings.Split(strings.TrimSuffix(string(stats), "\n"), "\n"), "")
		fmt.Fprintf(b, "List all changed paths with:\ngit diff --name-only %s --\n", briefQuote(span))
		fmt.Fprintf(b, "Read the diff with:\ngit diff %s --", briefQuote(span))
		var quoted strings.Builder
		for _, path := range paths {
			value := " " + briefQuote(path)
			if quoted.Len()+len(value) > briefPathListLimit {
				// With no path arguments, git shows the full diff.
				quoted.Reset()
				break
			}
			quoted.WriteString(value)
		}
		b.WriteString(quoted.String())
		b.WriteString("\n")
		return nil
	}
	fmt.Fprintf(b, "Diff text: %s\n", escaped)
	return nil
}

// renderBriefFence keeps newlines and escapes each line before it is fenced.
func renderBriefFence(b *strings.Builder, label, value string) {
	lines := strings.Split(value, "\n")
	fence := "```"
	for _, line := range lines {
		for strings.Contains(line, fence) {
			fence += "`"
		}
	}
	fmt.Fprintf(b, "%s:\n%s text\n", label, fence)
	for _, line := range lines {
		fmt.Fprintln(b, termsafe.Escape(line))
	}
	fmt.Fprintln(b, fence)
}

func briefQuote(value string) string {
	return "'" + strings.ReplaceAll(termsafe.EscapeRecovery(value), "'", "'\"'\"'") + "'"
}
